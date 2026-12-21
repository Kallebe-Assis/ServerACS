package acs_test

// Configurações (rede, IPs do painel, retenção), limite de sessões da porta CWMP, backup de configuração
// (exportar/importar e envio cifrado para a Central), backup no S3 e integração com o NetQuasar.
// S3 de verdade só com QACS_TEST_S3 (ex.: http://qacstestkey:qacs-test-secret-123@127.0.0.1:9010/qacs-teste).

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/acs"
	"github.com/Kallebe-Assis/ServerACS/internal/api"
	"github.com/Kallebe-Assis/ServerACS/internal/cfgbackup"
	"github.com/Kallebe-Assis/ServerACS/internal/config"
	"github.com/Kallebe-Assis/ServerACS/internal/dbbackup"
	"github.com/Kallebe-Assis/ServerACS/internal/license"
	"github.com/Kallebe-Assis/ServerACS/internal/nqint"
	"github.com/Kallebe-Assis/ServerACS/internal/objstore"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
	"github.com/Kallebe-Assis/ServerACS/internal/worker"
)

type panel struct {
	t   *testing.T
	url string
	cl  *http.Client
	hdr map[string]string
}

func (p *panel) call(method, path string, body any) (int, []byte) {
	p.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		rd = bytes.NewReader(j)
	}
	req, _ := http.NewRequest(method, p.url+"/api/v1"+path, rd)
	req.Header.Set("X-QACS", "1")
	for k, v := range p.hdr {
		req.Header.Set(k, v)
	}
	res, err := p.cl.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, raw
}

func newPanel(t *testing.T, a *api.Server) (*panel, func()) {
	srv := httptest.NewServer(a.Handler())
	jar, _ := cookiejar.New(nil)
	p := &panel{t: t, url: srv.URL, cl: &http.Client{Jar: jar}}
	if code, raw := p.call("POST", "/setup", map[string]string{"name": "Admin", "email": "admin@isp.test", "password": "senha-forte-1"}); code != 200 {
		t.Fatalf("setup %d %s", code, raw)
	}
	return p, srv.Close
}

func TestSystemSettingsNetworksAndRetention(t *testing.T) {
	cfg, st, q, reg := env(t)
	ctx := context.Background()
	cfg.SessionSecret = strings.Repeat("s", 40)
	a := &api.Server{Cfg: cfg, St: st, Q: q, Lic: license.New(cfg.DataDir, "test"), Drivers: reg}
	p, done := newPanel(t, a)
	defer done()

	if code, raw := p.call("PUT", "/settings/system", map[string]any{"cpe_networks": "10.0.0.0/8, 999.1.1.1"}); code != 400 {
		t.Fatalf("rede inválida aceita: %d %s", code, raw)
	}
	if code, _ := p.call("PUT", "/settings/system", map[string]any{"cpe_networks": "0.0.0.0/0"}); code != 400 {
		t.Fatal("0.0.0.0/0 deveria ser recusado")
	}
	code, raw := p.call("PUT", "/settings/system", map[string]any{"cpe_networks": "100.64.0.0/10 10.1.2.3"})
	if code != 200 || !strings.Contains(string(raw), `"cpe_networks":"100.64.0.0/10, 10.1.2.3/32"`) {
		t.Fatalf("salvar redes %d %s", code, raw)
	}
	if n := cfg.Networks(); len(n) != 2 || n[1].String() != "10.1.2.3/32" {
		t.Fatalf("redes em vigor: %v", n)
	}
	// porta CWMP: 127.0.0.1 é loopback (sempre liberado); a lista nova vale para o resto
	cw := acs.New(cfg, q, st, reg)
	req := httptest.NewRequest("POST", "/", strings.NewReader("x"))
	req.RemoteAddr = "192.168.0.10:5000"
	rec := httptest.NewRecorder()
	cw.Handler().ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("CPE fora das redes: esperava 403, veio %d", rec.Code)
	}
	// limpar volta ao padrão do ambiente
	if code, _ := p.call("PUT", "/settings/system", map[string]any{"cpe_networks": ""}); code != 200 || len(cfg.Networks()) != 1 {
		t.Fatalf("limpar redes: %d %v", code, cfg.Networks())
	}

	// IPs do painel: o painel fica atrás do Caddy (proxy confiável) → o IP do usuário vem do X-Forwarded-For
	cfg.TrustedProxies, _ = config.ParsePrefixes("127.0.0.0/8")
	p.hdr = map[string]string{"X-Forwarded-For": "198.51.100.7"}
	if code, raw := p.call("PUT", "/settings/system", map[string]any{"panel_allowed_ips": "203.0.113.0/24"}); code != 400 || !strings.Contains(string(raw), "lockout") {
		t.Fatalf("lista sem o próprio IP deveria ser recusada: %d %s", code, raw)
	}
	if code, raw := p.call("PUT", "/settings/system", map[string]any{"panel_allowed_ips": "203.0.113.0/24, 198.51.100.7"}); code != 200 {
		t.Fatalf("salvar IPs do painel %d %s", code, raw)
	}
	if code, _ := p.call("GET", "/auth/me", nil); code != 200 {
		t.Fatal("IP da lista deveria entrar")
	}
	p.hdr = map[string]string{"X-Forwarded-For": "192.0.2.50"}
	if code, raw := p.call("GET", "/auth/me", nil); code != 403 || !strings.Contains(string(raw), "ip_not_allowed") {
		t.Fatalf("IP fora da lista: %d %s", code, raw)
	}
	if code, _ := p.call("GET", "/health", nil); code != 200 {
		t.Fatal("health precisa responder sempre")
	}
	p.hdr = map[string]string{"X-Forwarded-For": "198.51.100.7"}
	if code, _ := p.call("PUT", "/settings/system", map[string]any{"panel_allowed_ips": ""}); code != 200 {
		t.Fatal("limpar IPs do painel")
	}
	p.hdr = nil

	// retenção
	if code, _ := p.call("PUT", "/settings/system", map[string]any{"retention": map[string]int{"metrics": 3}}); code != 400 {
		t.Fatal("retenção abaixo de 7 deveria ser recusada")
	}
	code, raw = p.call("PUT", "/settings/system", map[string]any{"retention": map[string]int{"metrics": 14, "audit": 90}})
	if code != 200 || !strings.Contains(string(raw), `"metrics":14`) || st.Retention(ctx, store.KeyRetAudit) != 90 {
		t.Fatalf("retenção %d %s", code, raw)
	}
	// o worker apaga pela retenção configurada
	id := newCPE(t, ctx, st, "RET1", "")
	_, _ = st.DB.Exec(ctx, `INSERT INTO cpe_events(cpe_id, ts, type) VALUES($1, now() - interval '20 days', 'boot'), ($1, now(), 'boot')`, id)
	_ = st.Set(ctx, store.KeyRetEvents, "10")
	(&worker.W{Q: q, St: st, Drivers: reg}).Daily(ctx)
	var n int
	_ = st.DB.QueryRow(ctx, `SELECT count(*) FROM cpe_events WHERE cpe_id=$1`, id).Scan(&n)
	if n != 1 {
		t.Fatalf("eventos depois da limpeza de 10 dias: %d", n)
	}
}

func TestCWMPBusyLimit(t *testing.T) {
	cfg, st, q, reg := env(t)
	cfg.MaxSessions = 2
	cw := acs.New(cfg, q, st, reg)
	// segura as 2 vagas com pedidos que demoram (corpo lento)
	srv := httptest.NewServer(cw.Handler())
	defer srv.Close()
	var wg sync.WaitGroup
	release := make(chan struct{})
	for i := 0; i < 2; i++ {
		pr, pw := io.Pipe()
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := http.Post(srv.URL+"/", "text/xml", pr)
			if err == nil {
				res.Body.Close()
			}
		}()
		go func() { _, _ = pw.Write([]byte("<x")); <-release; pw.Close() }()
	}
	time.Sleep(300 * time.Millisecond)
	res, err := http.Post(srv.URL+"/", "text/xml", strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	ra, _ := strconv.Atoi(res.Header.Get("Retry-After"))
	if res.StatusCode != 503 || ra < 30 || ra > 300 {
		t.Fatalf("esperava 503 com Retry-After 30–300, veio %d %q", res.StatusCode, res.Header.Get("Retry-After"))
	}
	if cw.Busy503.Load() != 1 {
		t.Fatalf("contador de 503: %d", cw.Busy503.Load())
	}
	close(release)
	wg.Wait()
	if config.DefaultMaxSessions(2000) != 300 || config.DefaultMaxSessions(50000) != 2000 {
		t.Fatal("limites padrão por faixa")
	}
}

// fakeCentral responde ao check-in e recebe o backup (decifra e confere como a Central faz).
type fakeCentral struct {
	t         *testing.T
	priv      ed25519.PrivateKey
	key       string
	request   atomic.Bool
	mu        sync.Mutex
	backups   [][]byte
	lastCheck map[string]any
}

func (f *fakeCentral) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	ts, nonce := r.Header.Get("X-NQ-Timestamp"), r.Header.Get("X-NQ-Nonce")
	if r.Header.Get("X-NQ-Signature") != license.RequestSignature(f.key, r.Method, r.URL.Path, ts, nonce, body) {
		http.Error(w, `{"error":"assinatura"}`, 401)
		return
	}
	switch r.URL.Path {
	case "/agent/v1/check":
		var in map[string]any
		_ = json.Unmarshal(body, &in)
		f.mu.Lock()
		f.lastCheck = in
		f.mu.Unlock()
		p := license.Payload{KeyID: r.Header.Get("X-NQ-Key-Id"), Nonce: nonce, Project: "QuasarACS", Status: "active",
			IssuedAt: time.Now().Unix(), ValidUntil: time.Now().Add(72 * time.Hour).Unix(), CheckEvery: 300,
			ConfigBackupRequested: f.request.Swap(false)}
		pb, _ := json.Marshal(p)
		_ = json.NewEncoder(w).Encode(map[string]string{"payload": base64.StdEncoding.EncodeToString(pb),
			"sig": base64.StdEncoding.EncodeToString(ed25519.Sign(f.priv, pb))})
	case "/agent/v1/config-backup":
		var in struct {
			Project, InstallID, Enc, Data string
		}
		var raw map[string]string
		_ = json.Unmarshal(body, &raw)
		in.Project, in.InstallID, in.Enc, in.Data = raw["project"], raw["install_id"], raw["enc"], raw["data"]
		sealed, _ := base64.StdEncoding.DecodeString(in.Data)
		block, _ := aes.NewCipher(license.ConfigBackupKey(f.key))
		aead, _ := cipher.NewGCM(block)
		if in.Project != "QuasarACS" || in.Enc != "aes-256-gcm+gzip" || len(sealed) < aead.NonceSize() {
			http.Error(w, `{"error":"formato"}`, 400)
			return
		}
		gz, err := aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], []byte("nq-config-backup|"+in.InstallID))
		if err != nil {
			http.Error(w, `{"error":"cifra"}`, 400)
			return
		}
		zr, _ := gzip.NewReader(bytes.NewReader(gz))
		plain, _ := io.ReadAll(zr)
		f.mu.Lock()
		f.backups = append(f.backups, plain)
		f.mu.Unlock()
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"ok":true}`))
	default:
		http.NotFound(w, r)
	}
}

func TestConfigBackupCentralAndImport(t *testing.T) {
	cfg, st, q, reg := env(t)
	ctx := context.Background()
	cfg.SessionSecret = strings.Repeat("s", 40)
	pub, priv, _ := ed25519.GenerateKey(nil)
	key := strings.Repeat("c", 32)
	fc := &fakeCentral{t: t, priv: priv, key: key}
	central := httptest.NewServer(fc)
	defer central.Close()
	t.Setenv("QACS_LICENSE_KEY", key)
	t.Setenv("QACS_CENTRAL_URL", central.URL)
	t.Setenv("QACS_CENTRAL_PUBKEY", base64.StdEncoding.EncodeToString(pub))
	lic := license.New(cfg.DataDir, "test")
	a := &api.Server{Cfg: cfg, St: st, Q: q, Lic: lic, Drivers: reg}
	a.Backup = cfgbackup.NewRunner(st, lic, "test", cfg.DataDir)
	lic.SetConfigBackup(func() any { return a.Backup.State() }, a.Backup.Request)
	lic.CheckNow(ctx)
	if !lic.Allowed() {
		t.Fatalf("licença: %+v", lic.Status())
	}
	if cb, ok := fc.lastCheck["config_backup"].(map[string]any); !ok || len(cb) != 0 {
		t.Fatalf("antes do 1º envio o check-in leva config_backup {}: %v", fc.lastCheck["config_backup"])
	}
	p, done := newPanel(t, a)
	defer done()

	// configuração que deve ir no backup
	_ = st.Set(ctx, store.KeyACSUser, "acs")
	_ = st.SetSecret(ctx, store.KeyACSPass, "senha-do-acs-xyz")
	_ = st.Set(ctx, store.KeyInformInterval, "600")
	_, _ = st.DB.Exec(ctx, `UPDATE alert_rules SET threshold=-9 WHERE type='signal_critical'`)
	_, _ = st.DB.Exec(ctx, `INSERT INTO subscribers(pppoe_base, name, source) VALUES('joao','João Silva','manual'), ('auto1','','pppoe_auto')`)

	if code, raw := p.call("POST", "/backup/config/send", nil); code != 200 || !strings.Contains(string(raw), "last_ok_at") {
		t.Fatalf("enviar para a Central %d %s", code, raw)
	}
	if len(fc.backups) != 1 {
		t.Fatalf("Central recebeu %d backups", len(fc.backups))
	}
	var b map[string]any
	_ = json.Unmarshal(fc.backups[0], &b)
	if b["_schema"].(map[string]any)["kind"] != "quasaracs_configuration" {
		t.Fatalf("kind: %v", b["_schema"])
	}
	txt := string(fc.backups[0])
	for _, want := range []string{`"senha-do-acs-xyz"`, `"inform_interval_s"`, `"João Silva"`, `"admin@isp.test"`} {
		if !strings.Contains(txt, want) {
			t.Fatalf("backup sem %s: %s", want, txt)
		}
	}
	if strings.Contains(txt, `"auto1"`) || strings.Contains(txt, `"setup_done"`) {
		t.Fatalf("backup levou assinante automático ou estado interno: %s", txt)
	}
	if cb, _ := fc.lastCheck["config_backup"].(map[string]any); cb["last_ok_at"] == nil {
		t.Fatalf("check-in depois do envio sem last_ok_at: %v", fc.lastCheck["config_backup"])
	}

	// a Central pede o backup no check-in → o runner envia
	fc.request.Store(true)
	rctx, cancel := context.WithCancel(ctx)
	go a.Backup.Run(rctx)
	lic.CheckNow(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for {
		fc.mu.Lock()
		n := len(fc.backups)
		fc.mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pedido da Central não gerou envio")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()

	// exportar arquivo, estragar a configuração e importar de volta
	code, file := p.call("GET", "/backup/config/export", nil)
	if code != 200 || !strings.Contains(string(file), "quasaracs_configuration") {
		t.Fatalf("exportar %d", code)
	}
	_ = st.SetSecret(ctx, store.KeyACSPass, "trocada")
	_ = st.Set(ctx, store.KeyInformInterval, "60")
	_, _ = st.DB.Exec(ctx, `UPDATE alert_rules SET threshold=-1 WHERE type='signal_critical'`)
	_, _ = st.DB.Exec(ctx, `DELETE FROM subscribers WHERE pppoe_base='joao'`)
	if code, raw := p.call("POST", "/backup/config/import?secrets=0", []byte(`{"_schema":{"kind":"netquasar_system_configuration"}}`)); code != 400 || !strings.Contains(string(raw), "outro sistema") {
		t.Fatalf("arquivo de outro sistema: %d %s", code, raw)
	}
	code, raw := p.call("POST", "/backup/config/import?secrets=1&users=1", file)
	if code != 200 {
		t.Fatalf("importar %d %s", code, raw)
	}
	var thr float64
	_ = st.DB.QueryRow(ctx, `SELECT threshold FROM alert_rules WHERE type='signal_critical'`).Scan(&thr)
	var subs int
	_ = st.DB.QueryRow(ctx, `SELECT count(*) FROM subscribers WHERE pppoe_base='joao' AND name='João Silva'`).Scan(&subs)
	if st.GetSecret(ctx, store.KeyACSPass) != "senha-do-acs-xyz" || st.Get(ctx, store.KeyInformInterval, "") != "600" || thr != -9 || subs != 1 {
		t.Fatalf("restauração incompleta: senha=%q intervalo=%q thr=%v subs=%d (%s)", st.GetSecret(ctx, store.KeyACSPass), st.Get(ctx, store.KeyInformInterval, ""), thr, subs, raw)
	}
}

func TestS3SignatureAWSExample(t *testing.T) {
	// exemplo da documentação da AWS (ListObjects, "Signature Calculations for the Authorization Header")
	c := &objstore.Client{Endpoint: "https://examplebucket.s3.amazonaws.com", Bucket: "-", AccessKey: "AKIAIOSFODNN7EXAMPLE",
		SecretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}
	got := c.Sign("GET", "examplebucket.s3.amazonaws.com", "/", "max-keys=2&prefix=J",
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
	if !strings.HasSuffix(got, "Signature=34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7") {
		t.Fatalf("assinatura SigV4 diferente do exemplo da AWS: %s", got)
	}
}

func TestS3BackupUpload(t *testing.T) {
	raw := os.Getenv("QACS_TEST_S3")
	if raw == "" {
		t.Skip("QACS_TEST_S3 não definido")
	}
	u, _ := url.Parse(raw)
	sec, _ := u.User.Password()
	_, st, _, _ := env(t)
	ctx := context.Background()
	bucket := strings.Trim(u.Path, "/")
	endpoint := u.Scheme + "://" + u.Host
	// cria o bucket (PUT /bucket) com o próprio cliente
	c := &objstore.Client{Endpoint: endpoint, Bucket: bucket, AccessKey: u.User.Username(), SecretKey: sec}
	if err := c.CreateBucket(ctx); err != nil {
		t.Fatalf("criar bucket: %v", err)
	}
	if err := c.Test(ctx, "qacs/"); err != nil {
		t.Fatalf("teste do S3: %v", err)
	}
	for k, v := range map[string]string{store.KeyS3Endpoint: endpoint, store.KeyS3Bucket: bucket, store.KeyS3Prefix: "qacs/",
		store.KeyS3AccessKey: u.User.Username(), store.KeyS3KeepDays: "30"} {
		_ = st.Set(ctx, k, v)
	}
	_ = st.SetSecret(ctx, store.KeyS3Secret, sec)
	if _, err := dbbackup.Upload(ctx, st, "x.dump", strings.NewReader("abc")); err != dbbackup.ErrDisabled {
		t.Fatalf("desligado deveria dar ErrDisabled: %v", err)
	}
	_ = st.Set(ctx, store.KeyS3Enabled, "1")
	data := bytes.Repeat([]byte("dump"), 300000)
	last, err := dbbackup.Upload(ctx, st, "quasaracs-20261221-024000-diario.dump", bytes.NewReader(data))
	if err != nil || !last.OK || last.Size != int64(len(data)) {
		t.Fatalf("envio: %v %+v", err, last)
	}
	objs, err := c.List(ctx, "qacs/")
	if err != nil || len(objs) == 0 || objs[0].Key != "qacs/quasaracs-20261221-024000-diario.dump" || objs[0].Size != int64(len(data)) {
		t.Fatalf("listagem: %v %+v", err, objs)
	}
	if l := dbbackup.LastResult(ctx, st); l == nil || !l.OK {
		t.Fatalf("resultado gravado: %+v", l)
	}
	if err := c.Delete(ctx, objs[0].Key); err != nil {
		t.Fatal(err)
	}
}

func TestNetQuasarIntegration(t *testing.T) {
	cfg, st, q, reg := env(t)
	ctx := context.Background()
	cfg.SessionSecret = strings.Repeat("s", 40)
	a := &api.Server{Cfg: cfg, St: st, Q: q, Lic: license.New(cfg.DataDir, "test"), Drivers: reg}
	p, done := newPanel(t, a)
	defer done()

	// webhook falso do NetQuasar
	var mu sync.Mutex
	var got []map[string]any
	var fail atomic.Bool
	secret := ""
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("X-NetQuasar-Signature") != nqint.Sign(secret, r.Header.Get("X-NetQuasar-Timestamp"), body) {
			http.Error(w, "assinatura", 401)
			return
		}
		if fail.Load() {
			http.Error(w, "fora", 500)
			return
		}
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		m["_event"] = r.Header.Get("X-NetQuasar-Event")
		mu.Lock()
		got = append(got, m)
		mu.Unlock()
	}))
	defer hook.Close()

	code, raw := p.call("PUT", "/settings/netquasar", map[string]any{"webhook_url": hook.URL, "panel_public_url": "https://acs.isp.test", "events": []string{"signal_critical", "mass_offline"}})
	var out struct{ Secret string }
	_ = json.Unmarshal(raw, &out)
	if code != 200 || len(out.Secret) < 32 {
		t.Fatalf("salvar integração %d %s", code, raw)
	}
	secret = out.Secret
	if code, raw := p.call("PUT", "/settings/netquasar", map[string]any{"webhook_url": hook.URL, "events": []string{"xyz"}}); code != 400 {
		t.Fatalf("tipo inválido aceito: %s", raw)
	}
	_, _ = p.call("PUT", "/settings/netquasar", map[string]any{"webhook_url": hook.URL, "panel_public_url": "https://acs.isp.test", "events": []string{"signal_critical", "mass_offline"}})
	if code, raw := p.call("POST", "/settings/netquasar/test", nil); code != 200 || !strings.Contains(string(raw), `"status":200`) {
		t.Fatalf("teste do webhook %d %s", code, raw)
	}

	weak := newCPE(t, ctx, st, "NQ-WEAK", `rx_power=-30, status='critical_signal', pppoe_username='ana@isp', pppoe_base='ana'`)
	hot := newCPE(t, ctx, st, "NQ-HOT", `temperature=95`)
	_ = hot
	w := &worker.W{Q: q, St: st, Drivers: reg, DiskUsage: func() (float64, error) { return 10, nil }}
	w.Alerts(ctx, false)
	n := &nqint.Notifier{St: st}
	n.Run(ctx)
	mu.Lock()
	if len(got) != 2 || got[1]["_event"] != "acs.alert.opened" {
		t.Fatalf("esperava ping + 1 alerta (temperatura não foi escolhida): %v", got)
	}
	al := got[1]["alert"].(map[string]any)
	cp := got[1]["cpe"].(map[string]any)
	if al["type"] != "signal_critical" || cp["pppoe_base"] != "ana" || cp["link"] != "https://acs.isp.test/cpes/"+weak {
		t.Fatalf("conteúdo do webhook: %v", got[1])
	}
	mu.Unlock()
	n.Run(ctx) // nada novo
	if len(got) != 2 {
		t.Fatalf("reenviou: %d", len(got))
	}
	// fecha o alerta; NetQuasar fora → espera e tenta de novo
	_, _ = st.DB.Exec(ctx, `UPDATE cpes SET rx_power=-18, status='online' WHERE id=$1`, weak)
	w.Alerts(ctx, false)
	fail.Store(true)
	n.Run(ctx)
	var attempts int
	var nqErr string
	_ = st.DB.QueryRow(ctx, `SELECT nq_attempts, nq_error FROM alerts WHERE type='signal_critical'`).Scan(&attempts, &nqErr)
	if attempts != 1 || !strings.Contains(nqErr, "500") {
		t.Fatalf("falha não registrada: %d %q", attempts, nqErr)
	}
	fail.Store(false)
	_, _ = st.DB.Exec(ctx, `UPDATE alerts SET nq_next_try_at = now() - interval '1 second'`)
	n.Run(ctx)
	if len(got) != 3 || got[2]["_event"] != "acs.alert.closed" {
		t.Fatalf("fechamento: %v", got)
	}

	// consulta assinada do NetQuasar
	sign := func(method, uri string, body []byte) map[string]string {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		return map[string]string{"X-NetQuasar-Timestamp": ts, "X-NetQuasar-Signature": nqint.SignRequest(secret, ts, method, uri, body)}
	}
	anon := &panel{t: t, url: p.url, cl: &http.Client{}}
	anon.hdr = sign("GET", "/api/v1/integrations/netquasar/cpe?pppoe=Ana@isp", nil)
	if code, raw := anon.call("GET", "/integrations/netquasar/cpe?pppoe=Ana@isp", nil); code != 200 || !strings.Contains(string(raw), `"serial_number":"NQ-WEAK"`) {
		t.Fatalf("consulta por PPPoE %d %s", code, raw)
	}
	anon.hdr = sign("GET", "/api/v1/integrations/netquasar/cpe?pppoe=outro", nil) // assinatura de outra consulta
	if code, _ := anon.call("GET", "/integrations/netquasar/cpe?pppoe=Ana@isp", nil); code != 401 {
		t.Fatal("assinatura de outra URL deveria ser recusada")
	}
	body := []byte(`{"items":[{"pppoe":"ana@isp","name":"Ana Souza","code":"C-10"},{"pppoe":"","name":"x"}]}`)
	anon.hdr = sign("PUT", "/api/v1/integrations/netquasar/subscribers", body)
	if code, raw := anon.call("PUT", "/integrations/netquasar/subscribers", body); code != 200 || string(bytes.TrimSpace(raw)) != `{"saved":1,"skipped":1}` {
		t.Fatalf("assinantes %d %s", code, raw)
	}
	var name string
	_ = st.DB.QueryRow(ctx, `SELECT s.name FROM cpes c JOIN subscribers s ON s.id=c.subscriber_id WHERE c.id=$1`, weak).Scan(&name)
	if name != "Ana Souza" {
		t.Fatalf("CPE não ligada ao assinante do NetQuasar: %q", name)
	}
	// link /abrir do painel usa /cpes/lookup
	if code, raw := p.call("GET", "/cpes/lookup?serial=nq-weak", nil); code != 200 || !strings.Contains(string(raw), weak) {
		t.Fatalf("lookup %d %s", code, raw)
	}
}

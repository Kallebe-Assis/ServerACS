package acs_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/acs"
	"github.com/Kallebe-Assis/ServerACS/internal/api"
	"github.com/Kallebe-Assis/ServerACS/internal/cfgbackup"
	"github.com/Kallebe-Assis/ServerACS/internal/license"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
	"github.com/Kallebe-Assis/ServerACS/internal/vcpe"
	"github.com/Kallebe-Assis/ServerACS/internal/worker"
)

// Rede de recuperação: nada sem liberação, bloqueio que derruba, e a volta completa de um roteador resetado.
func TestRecovery(t *testing.T) {
	cfg, st, q, reg := env(t)
	ctx := context.Background()
	cfg.SessionSecret = strings.Repeat("s", 40)
	a := &api.Server{Cfg: cfg, St: st, Q: q, Lic: license.New(cfg.DataDir, "test"), Drivers: reg}
	p, done := newPanel(t, a)
	defer done()
	_ = st.Set(ctx, store.KeyACSUser, "acs")
	_ = st.SetSecret(ctx, store.KeyACSPass, "senha-do-acs-123")
	srv := httptest.NewServer(acs.New(cfg, q, st, reg).Handler())
	defer srv.Close()
	w := &worker.W{Q: q, St: st, Drivers: reg, N: 1}
	call := func(method, path string, body any, code int, has string) []byte {
		t.Helper()
		got, raw := p.call(method, path, body)
		if got != code || !strings.Contains(string(raw), has) {
			t.Fatalf("%s %s: %d %s (esperava %d com %q)", method, path, got, raw, code, has)
		}
		return raw
	}
	type item struct {
		ID                      int64
		Serial, IP, State, Note string
		Other                   *string `json:"other_ip"`
		Twin                    bool
	}
	list := func() (out struct {
		Items  []item
		Blocks []struct {
			Serial string
			Hits   int
		}
	}) {
		t.Helper()
		_ = json.Unmarshal(call("GET", "/recovery", nil, 200, "items"), &out)
		return
	}
	count := func(sql string, args ...any) (n int) {
		t.Helper()
		if err := st.DB.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return
	}
	router := func(sn, ip string) *vcpe.CPE {
		c := vcpe.New(srv.URL+"/", "", "", sn)
		c.Dynamic()
		c.From(ip)
		return c
	}
	const sn, home, evil = "00EBD84E58B3", "127.0.9.10", "127.0.9.66"
	c := router(sn, home)

	// ---- desligada: sem senha não entra
	if err := c.Session(ctx); err == nil {
		t.Fatal("entrou sem senha com a recuperação desligada")
	}
	// ---- ligar
	call("PUT", "/recovery/network", map[string]string{"network": "127.0.9.0/24"}, 400, "URL do ACS")
	_ = st.Set(ctx, store.KeyACSPublicURL, "http://acs.isp.test:7547/")
	call("PUT", "/recovery/network", map[string]string{"network": "10.0.0.0/8"}, 400, "grande demais")
	call("PUT", "/recovery/network", map[string]string{"network": "127.0.0.0/24"}, 400, "Seu endereço")
	_, _ = st.DB.Exec(ctx, `INSERT INTO cpes(oui,serial_number,remote_ip,last_inform_at) VALUES('A','USO1','10.9.8.7',now())`)
	call("PUT", "/recovery/network", map[string]string{"network": "10.9.8.0/24"}, 409, "em uso")
	// duas faixas: um concentrador em cada
	call("PUT", "/recovery/network", map[string]string{"network": "127.0.9.0/24, 127.0.8.0/25"}, 200, "127.0.9.0/24, 127.0.8.0/25")
	other := router("OUTROBNG1", "127.0.8.20")
	if err := other.Session(ctx); err != nil || other.Get("ManagementServer.PeriodicInformInterval") != "60" {
		t.Fatalf("segunda faixa: %v %v", err, other.Log)
	}
	if err := router("FORA0001", "127.0.8.200").Session(ctx); err == nil {
		t.Fatal("fora das faixas entrou sem senha")
	}
	_, _ = st.DB.Exec(ctx, `DELETE FROM recovery_requests`)

	// ---- esperando: aparece na lista, não vira CPE e não recebe nada
	_, _ = st.DB.Exec(ctx, `INSERT INTO provisions(serial,config_enc) VALUES($1,$2)`, sn, st.Seal(store.Provision{SSID: "Casa", WiFiPass: "wifi-secreta", PPPoE: "joao", PPPPass: "ppp-secreta"}))
	c.Dynamic()
	if err := c.Session(ctx); err != nil {
		t.Fatal(err)
	}
	drain(t, ctx, q, w)
	if !slices.Equal(c.Log, []string{"SetParameterValues"}) || c.Get("ManagementServer.PeriodicInformInterval") != "60" {
		t.Fatalf("esperando liberação: %v", c.Log)
	}
	if err := c.Session(ctx, "2 PERIODIC"); err != nil || len(c.Log) != 0 {
		t.Fatalf("segunda chamada: %v %v", err, c.Log)
	}
	drain(t, ctx, q, w)
	if c.Get("WiFi.SSID.1.SSID") != "MERCUSYS_58B3" || c.Pass != "" || count(`SELECT count(*) FROM cpes WHERE serial_number=$1`, sn) != 0 || count(`SELECT count(*) FROM cpe_tasks`) != 0 {
		t.Fatal("recebeu configuração sem liberação")
	}
	l := list()
	if len(l.Items) != 1 || l.Items[0].State != "pending" || l.Items[0].IP != home {
		t.Fatalf("lista: %+v", l)
	}
	if raw := string(call("GET", "/recovery", nil, 200, `"has_pppoe_password":true`)); strings.Contains(raw, "secreta") {
		t.Fatal("senha na lista")
	}
	call("GET", "/recovery/pending", nil, 200, `"pending":1`)
	rid := "/recovery/" + strconv.FormatInt(l.Items[0].ID, 10)

	// ---- desta rede não se chega a mais nada: GET, firmware, corpo solto, painel
	hc := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(evil)}}).DialContext}}
	panel := httptest.NewServer(a.Handler())
	defer panel.Close()
	for _, u := range []string{srv.URL + "/", srv.URL + "/health", srv.URL + "/firmware/1/x/y", panel.URL + "/", panel.URL + "/api/health", panel.URL + "/api/v1/setup/status", panel.URL + "/api/v1/integrations/netquasar/cpe"} {
		if res, err := hc.Get(u); err == nil {
			t.Errorf("GET %s respondeu %d", u, res.StatusCode)
		}
	}
	for _, body := range []string{"", "lixo", strings.Repeat("x", 300<<10), `<Envelope><Body><TransferComplete/></Body></Envelope>`} {
		if res, err := hc.Post(srv.URL+"/", "text/xml", strings.NewReader(body)); err == nil {
			t.Errorf("POST solto respondeu %d", res.StatusCode)
		}
	}

	// ---- outro aparelho com o mesmo serial: avisa, e a liberação exige o endereço que a pessoa viu
	fake := router(sn, evil)
	_ = fake.Session(ctx)
	if x := list().Items[0]; x.IP != evil || x.Other == nil || *x.Other != home {
		t.Fatalf("não avisou o outro endereço: %+v", x)
	}
	rel := map[string]any{"ip": home, "pppoe_username": "joao", "ssid": "Casa", "vlan": 30, "keep": true}
	call("POST", rid+"/release", rel, 409, "mudou de endereço")
	_ = c.Session(ctx, "2 PERIODIC")
	call("POST", rid+"/release", map[string]any{"ip": home}, 400, "login PPPoE")
	call("POST", rid+"/release", map[string]any{"ip": home, "pppoe_username": "maria"}, 400, "senha do PPPoE")
	call("POST", rid+"/release", rel, 200, "cpe_id")

	// ---- liberado para um endereço: o imitador continua sem nada, e a mesma CPE na rede normal também não leva
	_ = fake.Session(ctx, "2 PERIODIC")
	if fake.Pass != "" || fake.Get("WiFi.SSID.1.SSID") == "Casa" || slices.Contains(fake.Log, "GetParameterValues") {
		t.Fatalf("o imitador recebeu configuração: %v", fake.Log)
	}
	normal := vcpe.New(srv.URL+"/", "acs", "senha-do-acs-123", sn)
	_ = normal.Session(ctx, "2 PERIODIC")
	if normal.Get("PPP.Interface.1.Username") != "fabrica" {
		t.Fatal("a ação da recuperação saiu pela rede normal")
	}
	q.R.FlushDB(ctx) // descarta o que o "normal" publicou

	// ---- cancelar vale na hora
	call("POST", rid+"/cancel", nil, 200, "ok")
	_ = c.Session(ctx, "2 PERIODIC")
	if c.Pass != "" || c.Get("WiFi.SSID.1.SSID") == "Casa" {
		t.Fatal("recebeu depois de cancelar")
	}

	// ---- liberado: sai do IP dinâmico para o PPPoE e volta pela rede normal com a senha que recebeu
	call("POST", rid+"/release", rel, 200, "cpe_id")
	if err := c.Session(ctx, "2 PERIODIC"); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]string{"PPP.Interface.4.Username": "joao", "PPP.Interface.4.Password": "ppp-secreta", "PPP.Interface.4.Enable": "1", "IP.Interface.1.LowerLayers": "Device.PPP.Interface.4.",
		"DHCPv4.Client.1.Enable": "0", "Ethernet.VLANTermination.1.VLANID": "30", "WiFi.SSID.1.SSID": "Casa", "WiFi.AccessPoint.1.Security.KeyPassphrase": "wifi-secreta",
		"ManagementServer.URL": "http://acs.isp.test:7547/", "ManagementServer.Username": "acs"} {
		if v := c.Get(n); v != want {
			t.Errorf("%s = %q, esperava %q (%v)", n, v, want, c.Log)
		}
	}
	call("GET", "/recovery", nil, 200, `"state":"sent"`)
	c.From("127.0.0.1")
	for range 2 {
		if err := c.Session(ctx, "1 BOOT"); err != nil {
			t.Fatal(err)
		}
		drain(t, ctx, q, w)
	}
	call("GET", "/recovery", nil, 200, `"state":"done"`)
	if n := count(`SELECT count(*) FROM cpe_tasks WHERE secret_enc IS NOT NULL AND status IN ('done','failed')`); n != 0 {
		t.Errorf("%d ações terminadas ainda com senha", n)
	}
	if n := count(`SELECT count(*) FROM cpes WHERE serial_number=$1 AND conn_req_state='set'`, sn); n != 1 {
		t.Error("não regravou as credenciais de chamada")
	}

	// ---- bloqueio: derruba na recuperação e na rede normal, mesmo com a senha certa, e cancela o que esperava
	id := ""
	_ = st.DB.QueryRow(ctx, `SELECT id::text FROM cpes WHERE serial_number=$1`, sn).Scan(&id)
	call("POST", "/cpes/"+id+"/tasks", map[string]any{"type": "pppoe", "pppoe": map[string]any{"username": "x", "password": "y"}}, 202, "")
	call("POST", "/blocks", map[string]string{"serial": strings.ToLower(sn), "reason": "teste"}, 200, "ok")
	if count(`SELECT count(*) FROM cpe_tasks WHERE status IN ('queued','running') OR secret_enc IS NOT NULL`) != 0 {
		t.Error("ação continuou aberta depois do bloqueio")
	}
	informs := count(`SELECT count(*) FROM cpe_events`)
	if err := c.Session(ctx, "1 BOOT"); err == nil || !strings.Contains(err.Error(), "EOF") {
		t.Errorf("bloqueado na rede normal: %v", err)
	}
	c.Dynamic()
	c.From(home)
	if err := c.Session(ctx); err == nil || !strings.Contains(err.Error(), "EOF") {
		t.Errorf("bloqueado na recuperação: %v", err)
	}
	drain(t, ctx, q, w)
	if count(`SELECT count(*) FROM cpe_events`) != informs {
		t.Error("o bloqueado entrou na fila")
	}
	call("POST", "/cpes/"+id+"/tasks", map[string]any{"type": "sync"}, 409, "bloqueado")
	call("POST", rid+"/release", rel, 409, "bloqueado")
	call("GET", "/cpes/"+id, nil, 200, `"blocked":true`)
	if l := list(); len(l.Items) != 0 || len(l.Blocks) != 1 || l.Blocks[0].Hits != 2 {
		t.Errorf("lista depois do bloqueio: %+v", l)
	}

	// ---- bloqueado no meio de uma sessão: a próxima mensagem já não passa
	call("DELETE", "/blocks/"+sn, nil, 200, "ok")
	call("DELETE", "/blocks/"+sn, nil, 404, "não está bloqueado")
	c.Dynamic()
	if err := c.Session(ctx); err != nil {
		t.Fatal(err)
	}
	call("POST", rid+"/release", rel, 200, "cpe_id")
	c.OnRPC = func(m string) {
		if m == "GetParameterValues" {
			c.OnRPC = nil
			call("POST", "/blocks", map[string]string{"serial": sn}, 200, "ok")
		}
	}
	if err := c.Session(ctx, "2 PERIODIC"); err == nil {
		t.Error("a sessão continuou depois do bloqueio")
	}
	if c.Get("WiFi.SSID.1.SSID") == "Casa" || c.Get("PPP.Interface.4.Username") != "" {
		t.Error("recebeu configuração depois de bloqueado")
	}

	// ---- roteador que recusa criar a conexão: explica, não deixa sobra e continua esperando
	r2 := router("RECUSA01", "127.0.9.20")
	_ = r2.Session(ctx)
	rid2 := "/recovery/" + strconv.FormatInt(list().Items[0].ID, 10)
	rel2 := map[string]any{"ip": "127.0.9.20", "pppoe_username": "ana", "pppoe_password": "x1"}
	call("POST", rid2+"/release", rel2, 200, "")
	r2.Refuse = "LowerLayers"
	_ = r2.Session(ctx, "2 PERIODIC")
	if !slices.Contains(r2.Log, "DeleteObject") || r2.Get("DHCPv4.Client.1.Enable") != "1" {
		t.Errorf("recusa: %v", r2.Log)
	}
	_ = r2.Session(ctx, "2 PERIODIC")
	call("GET", "/recovery", nil, 200, "9007")
	if x := list().Items[0]; x.State != "pending" {
		t.Errorf("depois da recusa: %+v", x)
	}

	// ---- um endereço não enche a lista de seriais inventados, nem martela a porta
	for i := range 6 {
		_ = router("FALSO00"+strconv.Itoa(i), evil).Session(ctx)
	}
	if n := count(`SELECT count(*) FROM recovery_requests WHERE serial LIKE 'FALSO%'`); n > 3 {
		t.Errorf("%d seriais inventados pelo mesmo endereço", n)
	}
	ok := 0
	for range 120 {
		if x := router("RAPIDO01", "127.0.9.77"); x.Session(ctx, "2 PERIODIC") == nil {
			ok++
		}
	}
	if ok > 90 {
		t.Errorf("%d sessões num minuto", ok)
	}

	var audit string
	_ = st.DB.QueryRow(ctx, `SELECT string_agg(new_value::text, ' ') FROM audit_logs`).Scan(&audit)
	if strings.Contains(audit, "secreta") {
		t.Error("senha na auditoria")
	}
	// ---- o backup leva os bloqueios e não religa a rede sozinho
	raw, _, err := cfgbackup.Export(ctx, st, "t")
	if err != nil {
		t.Fatal(err)
	}
	call("PUT", "/recovery/network", map[string]string{"network": ""}, 200, "")
	_, _ = st.DB.Exec(ctx, `DELETE FROM cpe_blocks`)
	if _, err := cfgbackup.Import(ctx, st, raw, cfgbackup.ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	if count(`SELECT count(*) FROM cpe_blocks WHERE serial=$1`, sn) != 1 || st.Get(ctx, store.KeyRecoveryNetworks, "") != "" {
		t.Error("restauração: bloqueio perdido ou rede religada")
	}
	// ---- desligar: a faixa volta a ser uma rede qualquer, que exige a senha
	call("PUT", "/recovery/network", map[string]string{"network": ""}, 200, "")
	if err := router("NOVO0001", home).Session(ctx); err == nil {
		t.Error("entrou sem senha com a recuperação desligada")
	}
}

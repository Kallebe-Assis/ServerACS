package acs_test

// Teste de ponta a ponta com PostgreSQL e Redis de verdade:
//   QACS_TEST_DB=postgres://postgres@localhost:5433/qacs_test?sslmode=disable QACS_TEST_REDIS=redis://localhost:6390/5 go test ./internal/acs
// Simula uma CPE TR-098 falando com a porta CWMP, roda o worker sobre a fila e confere banco, painel e ações.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/acs"
	"github.com/Kallebe-Assis/ServerACS/internal/api"
	"github.com/Kallebe-Assis/ServerACS/internal/config"
	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
	"github.com/Kallebe-Assis/ServerACS/internal/db"
	"github.com/Kallebe-Assis/ServerACS/internal/drivers"
	"github.com/Kallebe-Assis/ServerACS/internal/license"
	"github.com/Kallebe-Assis/ServerACS/internal/queue"
	"github.com/Kallebe-Assis/ServerACS/internal/secret"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
	"github.com/Kallebe-Assis/ServerACS/internal/worker"
)

const serial = "ZTEGC0FFEE01"

func env(t *testing.T) (*config.Config, *store.Store, *queue.Q, *drivers.Registry) {
	dbURL, rURL := os.Getenv("QACS_TEST_DB"), os.Getenv("QACS_TEST_REDIS")
	if dbURL == "" || rURL == "" {
		t.Skip("defina QACS_TEST_DB e QACS_TEST_REDIS")
	}
	ctx := context.Background()
	pool, err := db.Connect(ctx, dbURL, 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	box, _ := secret.New(strings.Repeat("k", 40))
	st := &store.Store{DB: pool, Box: box}
	q, err := queue.Open(ctx, rURL)
	if err != nil {
		t.Fatal(err)
	}
	q.R.FlushDB(ctx)
	reg, err := drivers.NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	nets, _ := config.ParsePrefixes("127.0.0.0/8")
	cfg := &config.Config{Role: "all", DataKey: strings.Repeat("k", 40), Tier: 2000, CWMPAddr: ":7547", CPENetworks: nets, DataDir: t.TempDir()}
	return cfg, st, q, reg
}

type cpe struct {
	t      *testing.T
	url    string
	client *http.Client
	auth   string
}

func (c *cpe) post(body string) (int, string) {
	c.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, c.url, strings.NewReader(body))
	if c.auth != "" {
		req.Header.Set("Authorization", c.auth)
	}
	res, err := c.client.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode == 401 {
		c.auth = cwmp.DigestAuthorization(res.Header.Get("WWW-Authenticate"), "POST", "/", "acs", "senha-do-acs-123")
	}
	return res.StatusCode, string(b)
}

func inform(events ...string) string {
	var ev strings.Builder
	for _, e := range events {
		ev.WriteString("<EventStruct><EventCode>" + e + "</EventCode><CommandKey></CommandKey></EventStruct>")
	}
	return `<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:cwmp="urn:dslforum-org:cwmp-1-0"><soap:Header><cwmp:ID>1</cwmp:ID></soap:Header><soap:Body><cwmp:Inform>
<DeviceId><Manufacturer>ZTE</Manufacturer><OUI>C0FFEE</OUI><ProductClass>F670L</ProductClass><SerialNumber>` + serial + `</SerialNumber></DeviceId>
<Event>` + ev.String() + `</Event><MaxEnvelopes>1</MaxEnvelopes><CurrentTime>2026-12-17T10:00:00</CurrentTime><RetryCount>0</RetryCount>
<ParameterList><ParameterValueStruct><Name>InternetGatewayDevice.DeviceInfo.SoftwareVersion</Name><Value>V9.0.10</Value></ParameterValueStruct>
<ParameterValueStruct><Name>InternetGatewayDevice.ManagementServer.ConnectionRequestURL</Name><Value>http://127.0.0.1:1/cr</Value></ParameterValueStruct></ParameterList>
</cwmp:Inform></soap:Body></soap:Envelope>`
}

func resp(method, inner string) string {
	return `<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:cwmp="urn:dslforum-org:cwmp-1-0"><soap:Header><cwmp:ID>x</cwmp:ID></soap:Header><soap:Body><cwmp:` +
		method + `>` + inner + `</cwmp:` + method + `></soap:Body></soap:Envelope>`
}

const gpvParams = `<ParameterList>
<ParameterValueStruct><Name>InternetGatewayDevice.DeviceInfo.UpTime</Name><Value>7200</Value></ParameterValueStruct>
<ParameterValueStruct><Name>InternetGatewayDevice.WANDevice.1.X_ZTE-COM_WANPONInterfaceConfig.RXPower</Name><Value>-19.8</Value></ParameterValueStruct>
<ParameterValueStruct><Name>InternetGatewayDevice.WANDevice.1.WANConnectionDevice.1.WANPPPConnection.1.Username</Name><Value>maria.souza@provedor</Value></ParameterValueStruct>
<ParameterValueStruct><Name>InternetGatewayDevice.WANDevice.1.WANConnectionDevice.1.WANPPPConnection.1.ConnectionStatus</Name><Value>Connected</Value></ParameterValueStruct>
<ParameterValueStruct><Name>InternetGatewayDevice.WANDevice.1.WANConnectionDevice.1.WANPPPConnection.1.ExternalIPAddress</Name><Value>100.64.9.9</Value></ParameterValueStruct>
<ParameterValueStruct><Name>InternetGatewayDevice.ManagementServer.PeriodicInformInterval</Name><Value>86400</Value></ParameterValueStruct>
<ParameterValueStruct><Name>InternetGatewayDevice.LANDevice.1.Hosts.Host.1.MACAddress</Name><Value>11:22:33:44:55:66</Value></ParameterValueStruct>
<ParameterValueStruct><Name>InternetGatewayDevice.LANDevice.1.Hosts.Host.1.Active</Name><Value>true</Value></ParameterValueStruct>
<ParameterValueStruct><Name>InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.SSID</Name><Value>Casa</Value></ParameterValueStruct>
<ParameterValueStruct><Name>InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.Channel</Name><Value>11</Value></ParameterValueStruct>
<ParameterValueStruct><Name>InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.TotalAssociations</Name><Value>2</Value></ParameterValueStruct>
</ParameterList>`

func drain(t *testing.T, ctx context.Context, q *queue.Q, w *worker.W) int {
	t.Helper()
	if err := q.EnsureGroup(ctx); err != nil {
		t.Fatal(err)
	}
	n := 0
	for {
		msgs, err := q.Read(ctx, "teste", 100, 100*time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) == 0 {
			return n
		}
		for _, m := range msgs {
			if err := w.Handle(ctx, m.Type, m.Data); err != nil {
				t.Fatalf("worker %s: %v", m.Type, err)
			}
			_ = q.Ack(ctx, m.ID)
			n++
		}
	}
}

func TestCPESessionEndToEnd(t *testing.T) {
	cfg, st, q, reg := env(t)
	ctx := context.Background()
	_ = st.Set(ctx, store.KeyACSUser, "acs")
	_ = st.SetSecret(ctx, store.KeyACSPass, "senha-do-acs-123")
	srv := httptest.NewServer(acs.New(cfg, q, st, reg).Handler())
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	c := &cpe{t: t, url: srv.URL + "/", client: &http.Client{Jar: jar}}
	w := &worker.W{Q: q, St: st, Drivers: reg, N: 1}

	// 1) sem credencial → desafio Digest; com credencial → InformResponse
	if code, _ := c.post(inform("0 BOOTSTRAP", "1 BOOT")); code != 401 {
		t.Fatalf("sem autenticação esperava 401, veio %d", code)
	}
	code, body := c.post(inform("0 BOOTSTRAP", "1 BOOT"))
	if code != 200 || !strings.Contains(body, "InformResponse") {
		t.Fatalf("Inform: %d %s", code, body)
	}
	// 2) POST vazio → coleta (GetParameterValues dos caminhos do driver genérico)
	code, body = c.post("")
	if code != 200 || !strings.Contains(body, "GetParameterValues") || !strings.Contains(body, "InternetGatewayDevice.WANDevice.") {
		t.Fatalf("esperava GPV: %d %s", code, body)
	}
	// 3) resposta da coleta → ACS grava intervalo + credenciais de Connection Request
	code, body = c.post(resp("GetParameterValuesResponse", gpvParams))
	if code != 200 || !strings.Contains(body, "SetParameterValues") || !strings.Contains(body, "PeriodicInformInterval") ||
		!strings.Contains(body, "ConnectionRequestUsername") || !strings.Contains(body, "qacs-ztegc0ffee01") {
		t.Fatalf("esperava SPV: %d %s", code, body)
	}
	code, _ = c.post(resp("SetParameterValuesResponse", "<Status>0</Status>"))
	if code != 204 {
		t.Fatalf("fim da sessão esperava 204, veio %d", code)
	}
	if n := drain(t, ctx, q, w); n != 3 {
		t.Fatalf("esperava 3 mensagens (inform, collect, settings), veio %d", n)
	}

	var id, status, pppoe, crState, crUser string
	var rx float32
	var desired, subID int64
	var crPass []byte
	err := st.DB.QueryRow(ctx, `SELECT id::text, status, pppoe_username, rx_power, conn_req_state, conn_req_user, conn_req_pass_enc,
		desired_interval_s, COALESCE(subscriber_id,0) FROM cpes WHERE serial_number=$1`, serial).
		Scan(&id, &status, &pppoe, &rx, &crState, &crUser, &crPass, &desired, &subID)
	if err != nil {
		t.Fatal(err)
	}
	if status != "online" || pppoe != "maria.souza@provedor" || rx != -19.8 || crState != "set" || crUser != "qacs-ztegc0ffee01" || subID == 0 {
		t.Fatalf("CPE gravada errada: %s %s %v %s %s sub=%d", status, pppoe, rx, crState, crUser, subID)
	}
	if desired < 279 || desired > 321 {
		t.Fatalf("intervalo desejado fora de 300±7%%: %d", desired)
	}
	if p, err := st.Box.OpenString(crPass); err != nil || len(p) != 24 {
		t.Fatalf("senha de Connection Request: %v %d", err, len(p))
	}
	var base string
	_ = st.DB.QueryRow(ctx, `SELECT pppoe_base FROM subscribers WHERE id=$1`, subID).Scan(&base)
	if base != "maria.souza" {
		t.Fatalf("assinante %q", base)
	}
	var metrics, hosts, events int
	_ = st.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM cpe_metrics WHERE cpe_id=$1), (SELECT count(*) FROM cpe_hosts WHERE cpe_id=$1),
		(SELECT count(*) FROM cpe_events WHERE cpe_id=$1)`, id).Scan(&metrics, &hosts, &events)
	if metrics != 1 || hosts != 1 || events < 2 {
		t.Fatalf("métricas=%d hosts=%d eventos=%d", metrics, hosts, events)
	}

	// 4) ação do painel: reiniciar → no próximo Inform o ACS manda Reboot
	var tid int64
	_ = st.DB.QueryRow(ctx, `INSERT INTO cpe_tasks(cpe_id,type,requested_by,expires_at) VALUES($1,'reboot','teste',now()+interval '30 minutes') RETURNING id`, id).Scan(&tid)
	if code, body = c.post(inform("2 PERIODIC")); code != 200 {
		t.Fatalf("Inform 2: %d %s", code, body)
	}
	code, body = c.post("")
	if code != 200 || !strings.Contains(body, "cwmp:Reboot") {
		t.Fatalf("esperava Reboot (coleta pulada: foi feita há menos de 60 s): %d %s", code, body)
	}
	if code, _ = c.post(resp("RebootResponse", "")); code != 204 {
		t.Fatalf("fim esperava 204: %d", code)
	}
	var tstatus string
	_ = st.DB.QueryRow(ctx, `SELECT status FROM cpe_tasks WHERE id=$1`, tid).Scan(&tstatus)
	if tstatus != "done" {
		t.Fatalf("tarefa reboot: %s", tstatus)
	}

	// 5) CPE que recusa a gravação em lote: o ACS separa e marca só o que ela recusou
	_, _ = st.DB.Exec(ctx, `UPDATE cpes SET conn_req_state='', interval_state='' WHERE id=$1`, id)
	drain(t, ctx, q, w)
	q.Forget(ctx, "collect:C0FFEE-"+serial)
	c.post(inform("6 CONNECTION REQUEST"))
	c.post("")
	_, body = c.post(resp("GetParameterValuesResponse", gpvParams))
	if !strings.Contains(body, "SetParameterValues") {
		t.Fatalf("esperava SPV: %s", body)
	}
	fault := `<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"><soap:Body><soap:Fault><faultcode>Client</faultcode><faultstring>CWMP fault</faultstring><detail><cwmp:Fault xmlns:cwmp="urn:dslforum-org:cwmp-1-0"><FaultCode>9001</FaultCode><FaultString>Request denied</FaultString></cwmp:Fault></detail></soap:Fault></soap:Body></soap:Envelope>`
	_, body = c.post(fault)
	if !strings.Contains(body, "PeriodicInformInterval") || strings.Contains(body, "ConnectionRequestUsername") {
		t.Fatalf("esperava SPV só do intervalo: %s", body)
	}
	_, body = c.post(resp("SetParameterValuesResponse", "<Status>0</Status>"))
	if !strings.Contains(body, "ConnectionRequestUsername") {
		t.Fatalf("esperava SPV só das credenciais: %s", body)
	}
	if code, _ = c.post(fault); code != 204 {
		t.Fatalf("esperava fim: %d", code)
	}
	drain(t, ctx, q, w)
	var ivs string
	_ = st.DB.QueryRow(ctx, `SELECT interval_state, conn_req_state FROM cpes WHERE id=$1`, id).Scan(&ivs, &crState)
	if ivs != "set" || crState != "refused" {
		t.Fatalf("esperava intervalo set e credenciais refused: %s %s", ivs, crState)
	}

	// 6) manutenção: partições e offline
	w.Daily(ctx)
	_, _ = st.DB.Exec(ctx, `UPDATE cpes SET last_inform_at = now() - interval '2 hours' WHERE id=$1`, id)
	wctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	_ = w.Run(wctx)
	cancel()
	_ = st.DB.QueryRow(ctx, `SELECT status FROM cpes WHERE id=$1`, id).Scan(&status)
	if status != "offline" {
		t.Fatalf("esperava offline: %s", status)
	}
}

func TestConnectionRequestDigest(t *testing.T) {
	a := &cwmp.Auth{User: "qacs-x", Pass: "p4ss", Secret: []byte("s")}
	hit := 0
	cpeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.Check(r) {
			a.Challenge(w)
			return
		}
		hit++
		w.WriteHeader(200)
	}))
	defer cpeSrv.Close()
	nets := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	if err := acs.ConnectionRequest(context.Background(), cpeSrv.URL+"/cr", "qacs-x", "p4ss", nets); err != nil || hit != 1 {
		t.Fatalf("connection request: %v hit=%d", err, hit)
	}
	if err := acs.ConnectionRequest(context.Background(), cpeSrv.URL+"/cr", "qacs-x", "errada", nets); err == nil {
		t.Fatal("senha errada deveria falhar")
	}
	if err := acs.ConnectionRequest(context.Background(), "http://10.9.9.9:7547/", "a", "b", nets); err != acs.ErrConnReqTarget {
		t.Fatalf("fora das redes de CPE deveria ser recusado: %v", err)
	}
}

func TestPanelSetupLoginAndCPEs(t *testing.T) {
	cfg, st, q, reg := env(t)
	ctx := context.Background()
	cfg.SessionSecret = strings.Repeat("s", 40)
	lic := license.New(cfg.DataDir, "test") // sem chave e sem Enforce = licença desligada
	a := &api.Server{Cfg: cfg, St: st, Q: q, Lic: lic, Drivers: reg}
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	cl := &http.Client{Jar: jar}
	call := func(method, path string, body any) (int, map[string]any, []byte) {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+"/api/v1"+path, rd)
		req.Header.Set("X-QACS", "1")
		req.Header.Set("Content-Type", "application/json")
		res, err := cl.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		return res.StatusCode, m, raw
	}
	if code, m, _ := call("GET", "/setup/status", nil); code != 200 || m["needs_setup"] != true {
		t.Fatalf("setup status %d %v", code, m)
	}
	if code, _, _ := call("GET", "/cpes", nil); code != 401 {
		t.Fatalf("sem login esperava 401: %d", code)
	}
	if code, m, _ := call("POST", "/setup", map[string]string{"name": "Admin", "email": "admin@isp.test", "password": "senha-forte-1"}); code != 200 {
		t.Fatalf("setup %d %v", code, m)
	}
	if code, _, _ := call("POST", "/setup", map[string]string{"name": "X", "email": "x@isp.test", "password": "senha-forte-1"}); code != 409 {
		t.Fatalf("segundo setup deveria ser 409: %d", code)
	}
	if code, m, _ := call("GET", "/settings/acs", nil); code != 200 || m["acs_username"] != "acs" || len(m["acs_password"].(string)) != 20 {
		t.Fatalf("credenciais ACS criadas no setup: %d %v", code, m)
	}
	_, _ = st.DB.Exec(ctx, `INSERT INTO cpes(oui,serial_number,manufacturer,product_class,pppoe_username,last_inform_at) VALUES('AA','S9','TP-Link','EX220','joao',now())`)
	code, m, _ := call("GET", "/cpes?q=ex220", nil)
	if code != 200 || m["total"].(float64) != 1 {
		t.Fatalf("lista %d %v", code, m)
	}
	id := m["items"].([]any)[0].(map[string]any)["id"].(string)
	if code, m, _ := call("POST", "/cpes/"+id+"/tasks", map[string]string{"type": "sync"}); code != 202 || m["connection_request"] != "unavailable" {
		t.Fatalf("tarefa %d %v", code, m)
	}
	if code, _, _ := call("POST", "/cpes/"+id+"/tasks", map[string]string{"type": "sync"}); code != 409 {
		t.Fatalf("tarefa repetida deveria ser 409: %d", code)
	}
	// usuário técnico de campo não pode reiniciar
	_, roles, raw := call("GET", "/roles", nil)
	_ = roles
	var rl []map[string]any
	_ = json.Unmarshal(raw, &rl)
	var field float64
	for _, r := range rl {
		if r["builtin"] == "field" {
			field = r["id"].(float64)
		}
	}
	if code, m, _ := call("POST", "/users", map[string]any{"name": "Téc", "email": "tec@isp.test", "password": "senha-tec-12", "role_id": field}); code != 200 {
		t.Fatalf("criar técnico %d %v", code, m)
	}
	call("POST", "/auth/logout", nil)
	if code, _, _ := call("POST", "/auth/login", map[string]string{"email": "tec@isp.test", "password": "errada!!"}); code != 401 {
		t.Fatal("senha errada deveria dar 401")
	}
	if code, _, _ := call("POST", "/auth/login", map[string]string{"email": "TEC@isp.test", "password": "senha-tec-12"}); code != 200 {
		t.Fatal("login do técnico")
	}
	if code, _, _ := call("POST", "/cpes/"+id+"/tasks", map[string]string{"type": "reboot"}); code != 403 {
		t.Fatalf("técnico não deveria reiniciar: %d", code)
	}
	if code, _, raw := call("GET", "/field/search?q=joao", nil); code != 200 || !strings.Contains(string(raw), "EX220") {
		t.Fatalf("modo campo %d %s", code, raw)
	}
	if code, _, _ := call("GET", "/users", nil); code != 403 {
		t.Fatalf("técnico não gerencia usuários: %d", code)
	}
	// sem o cabeçalho X-QACS um POST é recusado (CSRF)
	req, _ := http.NewRequest("POST", srv.URL+"/api/v1/auth/password", strings.NewReader(`{}`))
	res, _ := cl.Do(req)
	if res.StatusCode != 403 {
		t.Fatalf("CSRF: %d", res.StatusCode)
	}
	res.Body.Close()
	// interface servida
	res, _ = http.Get(srv.URL + "/campo")
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(b), "app.js") {
		t.Fatal("index.html não servido")
	}
	if m := a.Metrics(ctx); m["cpes_total"].(int64) != 1 {
		t.Fatalf("métricas do check-in: %v", m)
	}
}

package acs_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/Kallebe-Assis/ServerACS/internal/acs"
	"github.com/Kallebe-Assis/ServerACS/internal/api"
	"github.com/Kallebe-Assis/ServerACS/internal/license"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
	"github.com/Kallebe-Assis/ServerACS/internal/vcpe"
	"github.com/Kallebe-Assis/ServerACS/internal/worker"
)

// Gestão de ponta a ponta: painel → fila → sessão CWMP → CPE com memória → volta para o painel.
func TestManageCPE(t *testing.T) {
	cfg, st, q, reg := env(t)
	ctx := context.Background()
	cfg.SessionSecret = strings.Repeat("s", 40)
	p, done := newPanel(t, &api.Server{Cfg: cfg, St: st, Q: q, Lic: license.New(cfg.DataDir, "test"), Drivers: reg})
	defer done()
	_ = st.Set(ctx, store.KeyACSUser, "acs")
	_ = st.SetSecret(ctx, store.KeyACSPass, "senha-do-acs-123")
	srv := httptest.NewServer(acs.New(cfg, q, st, reg).Handler())
	defer srv.Close()
	w := &worker.W{Q: q, St: st, Drivers: reg, N: 1}
	const sn = "00EBD84E58B3"
	c := vcpe.New(srv.URL+"/", "acs", "senha-do-acs-123", sn)
	session := func(ev ...string) {
		t.Helper()
		if err := c.Session(ctx, ev...); err != nil {
			t.Fatal(err)
		}
		drain(t, ctx, q, w)
	}
	call := func(method, path string, body any, code int, has string) map[string]any {
		t.Helper()
		got, raw := p.call(method, path, body)
		if got != code || !strings.Contains(string(raw), has) {
			t.Fatalf("%s %s: %d %s (esperava %d com %q)", method, path, got, raw, code, has)
		}
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		return m
	}
	last := func(typ, status, has string) {
		t.Helper()
		var s, res string
		var sec []byte
		if err := st.DB.QueryRow(ctx, `SELECT status, COALESCE(result::text,'') || error_code, secret_enc FROM cpe_tasks WHERE type=$1 ORDER BY id DESC LIMIT 1`, typ).Scan(&s, &res, &sec); err != nil {
			t.Fatal(err)
		}
		if s != status || !strings.Contains(res, has) {
			t.Fatalf("%s: %s %s (esperava %s com %q)", typ, s, res, status, has)
		}
		if (s == "done" || s == "failed") && sec != nil {
			t.Fatalf("%s terminou e a senha continua guardada", typ)
		}
	}
	is := func(name, want string) {
		t.Helper()
		if v := c.Get(name); v != want {
			t.Fatalf("%s = %q, esperava %q", name, v, want)
		}
	}

	// ---- configuração automática: cadastro pelo serial, a CPE chega nova
	call("POST", "/provisions", map[string]any{"serial": sn, "ssid": "Casa", "pppoe_username": "joao"}, 400, "senha do Wi-Fi")
	call("POST", "/provisions", map[string]any{"serial": sn, "wifi_password": "12345678"}, 400, "Preencha")
	prov := call("POST", "/provisions", map[string]any{"serial": strings.ToLower(sn), "ssid": "Casa João", "wifi_password": "senha<&>1", "pppoe_username": "joao", "pppoe_password": "ppp1", "vlan": 30}, 200, "id")
	call("POST", "/provisions", map[string]any{"serial": sn, "ssid": "Outra", "wifi_password": "12345678"}, 409, "Já existe")
	pid := "/provisions/" + json.Number(jsonNum(prov["id"])).String()
	call("POST", pid+"/apply", nil, 409, "ainda não chegou")
	session() // nova: o ACS a conhece e enfileira
	session("2 PERIODIC")
	is("WiFi.SSID.1.SSID", "Casa João")
	is("WiFi.SSID.3.SSID", "Casa João")
	is("WiFi.AccessPoint.1.Security.KeyPassphrase", "senha<&>1")
	is("WiFi.SSID.2.SSID", "MEGuest_58B3") // a de visitantes não é tocada
	is("PPP.Interface.1.Username", "joao")
	is("PPP.Interface.1.Password", "ppp1")
	is("Ethernet.VLANTermination.1.VLANID", "30")
	last("wifi", "done", "gravou")
	last("pppoe", "running", "Esperando")
	session("2 PERIODIC")
	last("pppoe", "done", "conectada com o login joao")
	var id string
	_ = st.DB.QueryRow(ctx, `SELECT id::text FROM cpes WHERE serial_number=$1`, sn).Scan(&id)
	task := func(body map[string]any, code int, has string) {
		t.Helper()
		call("POST", "/cpes/"+id+"/tasks", body, code, has)
	}
	net := func(m map[string]any) map[string]any { return map[string]any{"type": "wifi", "networks": []any{m}} }

	// ---- Wi-Fi
	task(net(map[string]any{"index": "1", "password": "curta"}), 400, "8 a 63")
	task(net(map[string]any{"index": "1", "channel": 44}), 400, "Canal")
	task(net(map[string]any{"index": "7", "ssid": "x"}), 400, "última leitura")
	task(net(map[string]any{"index": "1", "ssid": "Casa Nova", "password": "senha-nova-1", "channel": 6}), 202, "queued")
	task(net(map[string]any{"index": "1", "ssid": "Outro"}), 409, "ação igual")
	_, raw := p.call("GET", "/cpes/"+id+"/tasks", nil)
	if strings.Contains(string(raw), "senha-nova-1") || !strings.Contains(string(raw), "Casa Nova") {
		t.Fatalf("a senha apareceu na lista de ações: %s", raw)
	}
	session("6 CONNECTION REQUEST")
	last("wifi", "done", "gravou")
	is("WiFi.SSID.1.SSID", "Casa Nova")
	is("WiFi.Radio.1.Channel", "6")
	is("WiFi.Radio.1.AutoChannelEnable", "false")
	is("WiFi.SSID.3.SSID", "Casa João")
	call("GET", "/cpes/"+id, nil, 200, `"ssid":"Casa Nova"`) // a coleta da mesma sessão já mostra
	var audit string
	_ = st.DB.QueryRow(ctx, `SELECT string_agg(new_value::text, ' ') FROM audit_logs`).Scan(&audit)
	if strings.Contains(audit, "senha-nova-1") || strings.Contains(audit, "ppp1") {
		t.Fatal("senha na auditoria")
	}
	c.Refuse = "KeyPassphrase"
	task(net(map[string]any{"index": "3", "password": "senha-nova-2"}), 202, "")
	session("6 CONNECTION REQUEST")
	last("wifi", "failed", "Device.WiFi.AccessPoint.3.Security.KeyPassphrase (9007)")
	c.Refuse = ""

	// ---- PPPoE
	task(map[string]any{"type": "pppoe", "pppoe": map[string]any{"username": "maria"}}, 400, "senha do login novo")
	task(map[string]any{"type": "pppoe", "pppoe": map[string]any{"username": "maria", "password": "ppp2"}}, 202, "")
	session("6 CONNECTION REQUEST")
	last("pppoe", "running", "")
	session("2 PERIODIC")
	last("pppoe", "done", "maria")

	// ---- padrão de fábrica: volta e recebe o que tinha por último, não o cadastro velho
	task(map[string]any{"type": "factory_reset"}, 202, "")
	session("6 CONNECTION REQUEST")
	last("factory_reset", "done", "padrão de fábrica")
	is("WiFi.SSID.1.SSID", "MERCUSYS_58B3")
	session()
	session("2 PERIODIC")
	session("2 PERIODIC")
	is("WiFi.SSID.1.SSID", "Casa Nova")
	is("WiFi.AccessPoint.1.Security.KeyPassphrase", "senha-nova-1")
	is("WiFi.SSID.3.SSID", "Casa João")
	is("WiFi.AccessPoint.3.Security.KeyPassphrase", "senha<&>1")
	is("PPP.Interface.1.Username", "maria")
	is("PPP.Interface.1.Password", "ppp2")
	last("pppoe", "done", "maria")
	call("GET", "/provisions", nil, 200, `"ssid":"Casa Nova"`)
	_, raw = p.call("GET", "/provisions", nil)
	if strings.Contains(string(raw), "senha-nova-1") || strings.Contains(string(raw), "ppp2") {
		t.Fatal("senha na lista de cadastros")
	}
	call("GET", "/provisions?q=MARIA", nil, 200, `"total":1`)
	call("GET", "/provisions?q=ninguem", nil, 200, `"items":[],"total":0`)
	// CPE que manda BOOTSTRAP a cada boot: já está certa, nada é regravado
	session("0 BOOTSTRAP")
	session("2 PERIODIC")
	last("wifi", "done", "já estava assim")
	last("pppoe", "done", "já estava assim")
	if slices.Contains(c.Log, "SetParameterValues") {
		t.Fatalf("regravou: %v", c.Log)
	}
	// alterar o cadastro sem digitar a senha mantém a guardada
	call("PUT", pid, map[string]any{"ssid": "Final", "pppoe_username": "maria"}, 200, "")
	call("POST", pid+"/apply", nil, 202, "")
	session("6 CONNECTION REQUEST")
	is("WiFi.SSID.1.SSID", "Final")
	is("WiFi.AccessPoint.1.Security.KeyPassphrase", "senha-nova-1")

	// ---- firmware: vários pedaços, conferido byte a byte
	session("2 PERIODIC")
	file := bytes.Repeat([]byte("QuasarACS firmware "), 150000) // 2,7 MB
	sum := sha256.Sum256(file)
	upload := func(b []byte, q string) (int, string) {
		req, _ := http.NewRequest("POST", p.url+"/api/v1/firmwares?"+q, bytes.NewReader(b))
		req.Header.Set("X-QACS", "1")
		res, err := p.cl.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		r, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(r)
	}
	good := "name=" + url.QueryEscape(`C:\fakepath\MR30G v1.16.bin`) + "&version=1.16.0&cpe=" + id
	if code, r := upload([]byte("nada"), good); code != 400 {
		t.Fatalf("arquivo vazio: %d %s", code, r)
	}
	if code, r := upload(file, "name=a.bin&version=1&cpe=x"); code != 400 {
		t.Fatalf("sem modelo: %d %s", code, r)
	}
	code, r := upload(file, good)
	if code != 200 || !strings.Contains(r, hex.EncodeToString(sum[:])) {
		t.Fatalf("envio: %d %s", code, r)
	}
	var fw struct{ ID int64 }
	_ = json.Unmarshal([]byte(r), &fw)
	call("GET", "/firmwares", nil, 200, `"complete": true`)
	fid := "/firmwares/" + jsonNum(float64(fw.ID))
	_, _ = st.DB.Exec(ctx, `UPDATE cpes SET hardware_version='MR30G 1.0' WHERE id=$1`, id)
	task(map[string]any{"type": "firmware", "firmware_id": fw.ID}, 400, "outro modelo")
	_, _ = st.DB.Exec(ctx, `UPDATE cpes SET hardware_version='MR30G 1.20' WHERE id=$1`, id)
	task(map[string]any{"type": "firmware", "firmware_id": fw.ID}, 202, "")
	call("DELETE", fid, nil, 409, "baixando")
	session("6 CONNECTION REQUEST")
	last("firmware", "running", "baixando")
	if c.Got != hex.EncodeToString(sum[:]) {
		t.Fatalf("a CPE recebeu outro arquivo: %s", c.Got)
	}
	session()
	last("firmware", "done", "para 1.16.0 Build 261201")
	c.Update = "" // o download falha
	task(map[string]any{"type": "firmware", "firmware_id": fw.ID}, 202, "")
	session("6 CONNECTION REQUEST")
	session()
	last("firmware", "failed", "9010")
	// o endereço não serve sem a chave nem depois de a ação terminar
	if res, err := http.Get(srv.URL + "/firmware/1/00/a.bin"); err != nil || res.StatusCode != 404 {
		t.Fatalf("firmware sem chave: %v %v", res, err)
	}
	_, _ = st.DB.Exec(ctx, `DELETE FROM firmware_chunks`)
	task(map[string]any{"type": "firmware", "firmware_id": fw.ID}, 400, "não está no servidor")
	call("DELETE", fid, nil, 200, "ok")
	call("DELETE", pid, nil, 200, "ok")

	// ---- permissões: o Suporte muda Wi-Fi e mais nada daqui
	call("POST", "/users", map[string]any{"name": "N1", "email": "n1@isp.test", "password": "senha-n1-123", "role_id": 3}, 200, "")
	call("POST", "/auth/logout", nil, 200, "")
	call("POST", "/auth/login", map[string]string{"email": "n1@isp.test", "password": "senha-n1-123"}, 200, "")
	task(map[string]any{"type": "factory_reset"}, 403, "")
	task(map[string]any{"type": "pppoe"}, 403, "")
	call("GET", "/provisions", nil, 403, "")
	call("GET", "/firmwares", nil, 403, "")
	task(net(map[string]any{"index": "1", "enabled": false}), 202, "")
	session("6 CONNECTION REQUEST")
	is("WiFi.AccessPoint.1.Enable", "false")
	is("WiFi.SSID.1.Enable", "false")
}

func jsonNum(v any) string { b, _ := json.Marshal(v); return string(b) }

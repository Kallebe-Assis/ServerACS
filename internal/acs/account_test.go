package acs_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/api"
	"github.com/Kallebe-Assis/ServerACS/internal/license"
)

// Minha conta: sessões, troca de senha, aparência e 2FA exigido pelo perfil.
func TestAccountSessionsPasswordAnd2FA(t *testing.T) {
	cfg, st, q, reg := env(t)
	ctx := context.Background()
	cfg.SessionSecret = strings.Repeat("s", 40)
	p, done := newPanel(t, &api.Server{Cfg: cfg, St: st, Q: q, Lic: license.New(cfg.DataDir, "test"), Drivers: reg})
	defer done()
	login := func(pass string) *panel {
		jar, _ := cookiejar.New(nil)
		o := &panel{t: t, url: p.url, cl: &http.Client{Jar: jar}}
		if code, raw := o.call("POST", "/auth/login", map[string]string{"email": "admin@isp.test", "password": pass}); code != 200 {
			t.Fatalf("login %d %s", code, raw)
		}
		return o
	}
	want := func(who *panel, method, path string, body any, code int, has string) []byte {
		t.Helper()
		c, raw := who.call(method, path, body)
		if c != code || !strings.Contains(string(raw), has) {
			t.Fatalf("%s %s: %d %s (esperava %d com %q)", method, path, c, raw, code, has)
		}
		return raw
	}
	type sess struct {
		ID      string
		Current bool
	}
	sessions := func() []sess {
		var o struct{ Sessions []sess }
		if err := json.Unmarshal(want(p, "GET", "/auth/profile", nil, 200, `"activity"`), &o); err != nil {
			t.Fatal(err)
		}
		return o.Sessions
	}
	b, c := login("senha-forte-1"), login("senha-forte-1")
	xs := sessions()
	if len(xs) != 3 || !xs[0].Current || xs[1].Current || len(xs[1].ID) != 16 {
		t.Fatalf("sessões: %+v", xs)
	}
	want(p, "DELETE", "/auth/sessions/"+xs[0].ID, nil, 404, "encerrada") // a própria só sai por "Sair"
	want(p, "DELETE", "/auth/sessions/"+xs[1].ID, nil, 200, `"ended":1`)
	if n := len(sessions()); n != 2 {
		t.Fatalf("depois de encerrar uma: %d", n)
	}
	// trocar a senha derruba as outras e mantém a atual
	want(p, "POST", "/auth/password", map[string]string{"current": "errada", "new": "senha-forte-2"}, 400, "Senha atual incorreta")
	want(p, "POST", "/auth/password", map[string]string{"current": "senha-forte-1", "new": "senha-forte-2"}, 200, "")
	want(b, "GET", "/auth/me", nil, 401, "unauthenticated")
	want(c, "GET", "/auth/me", nil, 401, "unauthenticated")
	want(p, "PUT", "/auth/me", map[string]string{"name": " Nova Pessoa ", "theme": "light"}, 200, "")
	want(p, "GET", "/auth/me", nil, 200, `"theme":"light"`)
	want(p, "GET", "/auth/me", nil, 200, `"name":"Nova Pessoa"`)
	want(p, "PUT", "/auth/me", map[string]string{"theme": "rosa"}, 400, "Aparência")
	want(p, "PUT", "/auth/me", map[string]string{"name": "  "}, 400, "nome")
	// perfil exige 2FA: só a própria conta abre até ligar; depois não dá para desligar
	if _, err := st.DB.Exec(ctx, `UPDATE roles SET require_2fa=true WHERE builtin='admin'`); err != nil {
		t.Fatal(err)
	}
	want(p, "GET", "/cpes", nil, 403, "2fa_required")
	var k struct{ Secret, QR string }
	_ = json.Unmarshal(want(p, "POST", "/auth/2fa/setup", nil, 200, "data:image/png;base64,"), &k)
	code, _ := api.TOTPCode(k.Secret, time.Now())
	want(p, "POST", "/auth/2fa/enable", map[string]string{"code": code}, 200, "")
	want(p, "GET", "/cpes", nil, 200, "")
	want(p, "POST", "/auth/2fa/disable", map[string]string{"code": code}, 400, "2fa_required")
}

func TestExportNotesAndClearErrors(t *testing.T) {
	cfg, st, q, reg := env(t)
	ctx := context.Background()
	cfg.SessionSecret = strings.Repeat("s", 40)
	p, done := newPanel(t, &api.Server{Cfg: cfg, St: st, Q: q, Lic: license.New(cfg.DataDir, "test"), Drivers: reg})
	defer done()
	var id string
	if err := st.DB.QueryRow(ctx, `INSERT INTO cpes(oui,serial_number,manufacturer,product_class,rx_power) VALUES('A','S1','=1+1','F670L',-20.5) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if code, raw := p.call("PUT", "/cpes/"+id+"/notes", map[string]string{"notes": "Torre 2; fundos"}); code != 200 {
		t.Fatalf("anotar %d %s", code, raw)
	}
	if code, _ := p.call("PUT", "/cpes/"+id+"/notes", map[string]string{"notes": strings.Repeat("a", 2001)}); code != 400 {
		t.Fatal("anotação longa aceita")
	}
	if code, _ := p.call("PUT", "/cpes/00000000-0000-0000-0000-000000000000/notes", map[string]string{"notes": "x"}); code != 404 {
		t.Fatal("CPE inexistente aceita")
	}
	code, raw := p.call("GET", "/cpes/export", nil)
	if s := string(raw); code != 200 || !strings.Contains(s, "S1;'=1+1;F670L") || !strings.Contains(s, "-20,50") || !strings.Contains(s, `"Torre 2; fundos"`) {
		t.Fatalf("planilha %d %s", code, raw)
	}
	if code, raw := p.call("GET", "/nao-existe", nil); code != 404 || !strings.Contains(string(raw), "não existe nesta versão") {
		t.Fatalf("endereço desconhecido %d %s", code, raw)
	}
	u := map[string]any{"name": "B", "email": "admin@isp.test", "password": "senha-forte-1", "role_id": 1}
	if code, raw := p.call("POST", "/users", u); code != 409 || !strings.Contains(string(raw), "Já existe") {
		t.Fatalf("e-mail repetido %d %s", code, raw)
	}
	// banco fora do ar: nem "salvo", nem "faça login"
	st.DB.Close()
	if code, raw := p.call("GET", "/auth/me", nil); code != 503 || !strings.Contains(string(raw), "banco de dados") {
		t.Fatalf("banco fora: %d %s", code, raw)
	}
	if code, raw := p.call("GET", "/setup/status", nil); code != 503 || strings.Contains(string(raw), "needs_setup") {
		t.Fatalf("banco fora não é servidor novo: %d %s", code, raw)
	}
}

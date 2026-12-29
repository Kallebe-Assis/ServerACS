package acs_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Kallebe-Assis/ServerACS/internal/acs"
	"github.com/Kallebe-Assis/ServerACS/internal/api"
	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
	"github.com/Kallebe-Assis/ServerACS/internal/license"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

// A Adoção mostra quem foi recusado e por quê; o endereço some quando a CPE consegue informar.
func TestAdoptionRefusedAndArrivals(t *testing.T) {
	cfg, st, q, reg := env(t)
	ctx := context.Background()
	cfg.SessionSecret = strings.Repeat("s", 40)
	q.R.Del(ctx, "qacs:refused")
	p, done := newPanel(t, &api.Server{Cfg: cfg, St: st, Q: q, Lic: license.New(cfg.DataDir, "test"), Drivers: reg})
	defer done()
	_ = st.Set(ctx, store.KeyACSUser, "acs")
	_ = st.SetSecret(ctx, store.KeyACSPass, "senha-do-acs-123")
	srv := httptest.NewServer(acs.New(cfg, q, st, reg).Handler())
	defer srv.Close()
	post := func(auth string) string {
		req, _ := http.NewRequest("POST", srv.URL+"/", strings.NewReader(inform("0 BOOTSTRAP")))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.Header.Get("WWW-Authenticate")
	}
	type out struct {
		Refused []struct{ IP, Why string }
		Recent  []struct {
			Serial string `json:"serial_number"`
		}
	}
	read := func() (o out) {
		code, raw := p.call("GET", "/adoption", nil)
		if code != 200 || json.Unmarshal(raw, &o) != nil {
			t.Fatalf("adoption %d %s", code, raw)
		}
		return
	}
	ch := post("") // o primeiro pedido sem credencial é o normal do Digest: não é recusa
	if o := read(); len(o.Refused) != 0 {
		t.Fatalf("o desafio não é recusa: %+v", o)
	}
	post(cwmp.DigestAuthorization(ch, "POST", "/", "tecnico", "x"))
	if o := read(); len(o.Refused) != 1 || o.Refused[0].Why != "usuário do ACS errado" {
		t.Fatalf("usuário errado: %+v", o)
	}
	post(cwmp.DigestAuthorization(ch, "POST", "/", "acs", "x"))
	if o := read(); len(o.Refused) != 1 || o.Refused[0].Why != "senha do ACS errada" {
		t.Fatalf("senha errada: %+v", o)
	}
	if _, err := st.DB.Exec(ctx, `INSERT INTO cpes(oui,serial_number,remote_ip,last_inform_at) VALUES('AA','NOVA1',$1::inet,now()+interval '1 second')`, read().Refused[0].IP); err != nil {
		t.Fatal(err)
	}
	if o := read(); len(o.Refused) != 0 || len(o.Recent) != 1 || o.Recent[0].Serial != "NOVA1" {
		t.Fatalf("depois de informar: %+v", o)
	}
}

func TestListSortAndAuditFilter(t *testing.T) {
	cfg, st, q, reg := env(t)
	ctx := context.Background()
	cfg.SessionSecret = strings.Repeat("s", 40)
	p, done := newPanel(t, &api.Server{Cfg: cfg, St: st, Q: q, Lic: license.New(cfg.DataDir, "test"), Drivers: reg})
	defer done()
	if _, err := st.DB.Exec(ctx, `INSERT INTO cpes(oui,serial_number,manufacturer,rx_power) VALUES('A','S1','ZTE',-20),('A','S2','HUAWEI',-28),('A','S3','Huawei',NULL)`); err != nil {
		t.Fatal(err)
	}
	order := func(qs string) string {
		_, raw := p.call("GET", "/cpes?"+qs, nil)
		var r struct {
			Items []struct {
				ID     string
				Serial string `json:"serial_number"`
			}
		}
		_ = json.Unmarshal(raw, &r)
		s := ""
		for _, c := range r.Items {
			s += c.Serial + " "
		}
		return strings.TrimSpace(s)
	}
	for qs, want := range map[string]string{
		"sort=rx": "S2 S1 S3", "sort=rx&dir=desc": "S1 S2 S3", "sort=serial&dir=desc": "S3 S2 S1",
		"sort=serial&q=huawei": "S2 S3", "sort=serial&dir=;drop": "S1 S2 S3",
	} {
		if got := order(qs); got != want {
			t.Errorf("%s: %q, esperava %q", qs, got, want)
		}
	}
	var id string
	_ = st.DB.QueryRow(ctx, `SELECT id::text FROM cpes WHERE serial_number='S1'`).Scan(&id)
	if code, raw := p.call("DELETE", "/cpes/"+id, nil); code != 200 {
		t.Fatalf("apagar %d %s", code, raw)
	}
	if code, _ := p.call("DELETE", "/cpes/"+id, nil); code != 404 {
		t.Fatalf("apagar de novo: %d", code)
	}
	count := func(qs string) int {
		_, raw := p.call("GET", "/audit?"+qs, nil)
		var r []any
		if json.Unmarshal(raw, &r) != nil {
			t.Fatalf("auditoria: %s", raw)
		}
		return len(r)
	}
	if count("q=s1") != 1 || count("who=system&q=s1") != 0 || count("q=nada-disso") != 0 {
		t.Errorf("filtro da auditoria: %d %d %d", count("q=s1"), count("who=system&q=s1"), count("q=nada-disso"))
	}
}

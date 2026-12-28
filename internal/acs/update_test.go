package acs_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/api"
	"github.com/Kallebe-Assis/ServerACS/internal/license"
	"github.com/Kallebe-Assis/ServerACS/internal/update"
)

// Saúde em /api/health, alterações pausadas durante a atualização e favoritos.
func TestHealthUpdateGateAndFavorites(t *testing.T) {
	cfg, st, q, reg := env(t)
	cfg.SessionSecret = strings.Repeat("s", 40)
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "estado"), 0o755)
	a := &api.Server{Cfg: cfg, St: st, Q: q, Lic: license.New(cfg.DataDir, "test"), Drivers: reg, Update: &update.Checker{Dir: update.Dir(dir)}}
	p, done := newPanel(t, a)
	defer done()

	res, err := http.Get(p.url + "/api/health")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("saúde %v %v", res, err)
	}
	res.Body.Close()

	var id string
	if err := st.DB.QueryRow(t.Context(), `INSERT INTO cpes(serial_number,oui) VALUES('FAV1','AABBCC') RETURNING id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if code, raw := p.call("PUT", "/cpes/"+id+"/favorite", nil); code != 200 {
		t.Fatalf("favoritar %d %s", code, raw)
	}
	if _, raw := p.call("GET", "/cpes?status=favorite&q=fav", nil); !strings.Contains(string(raw), `"total":1`) || !strings.Contains(string(raw), `"favorite":true`) {
		t.Fatalf("lista de favoritas %s", raw)
	}

	_ = os.WriteFile(filepath.Join(dir, "estado", "inicio"), []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0o644)
	if code, raw := p.call("DELETE", "/cpes/"+id+"/favorite", nil); code != 503 || !strings.Contains(string(raw), `"updating"`) {
		t.Fatalf("alteração durante a atualização: %d %s", code, raw)
	}
	if code, _ := p.call("GET", "/cpes/"+id, nil); code != 200 {
		t.Fatal("ler deveria continuar liberado")
	}
	if _, raw := p.call("GET", "/notice", nil); !strings.Contains(string(raw), `"updating":true`) {
		t.Fatalf("aviso %s", raw)
	}
	_ = os.WriteFile(filepath.Join(dir, "estado", "resultado"), []byte("0"), 0o644)
	if code, _ := p.call("DELETE", "/cpes/"+id+"/favorite", nil); code != 200 {
		t.Fatal("alterações deveriam voltar ao terminar")
	}
	if _, raw := p.call("GET", "/cpes?status=favorite", nil); !strings.Contains(string(raw), `"total":0`) {
		t.Fatalf("desfavoritar %s", raw)
	}
}

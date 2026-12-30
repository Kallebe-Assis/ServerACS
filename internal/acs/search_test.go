package acs_test

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/Kallebe-Assis/ServerACS/internal/api"
	"github.com/Kallebe-Assis/ServerACS/internal/license"
)

// Busca: do jeito que a pessoa copia da tela, da etiqueta ou de outro sistema.
func TestSearch(t *testing.T) {
	cfg, st, q, reg := env(t)
	cfg.SessionSecret = strings.Repeat("s", 40)
	p, done := newPanel(t, &api.Server{Cfg: cfg, St: st, Q: q, Lic: license.New(cfg.DataDir, "test"), Drivers: reg})
	defer done()
	if _, err := st.DB.Exec(context.Background(), `INSERT INTO cpes(oui,serial_number,manufacturer,product_class,mac_wan,pppoe_username,remote_ip) VALUES
		('A','SN0001','MERCUSYS','MR30G','00:eb:d8:4e:58:b3','joao_silva','100.64.10.214'),
		('A','SN0002','ZTE','F670L','AA:BB:CC:DD:EE:02','joaoxsilva','100.64.10.215')`); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]int64{
		"": 2, " sn0001 ": 1, "mercusys mr30g": 1, "mr30g joao": 1, "zte mr30g": 0, "00:EB:D8:4E:58:B3": 1, "00ebd84e58b3": 1, "00-eb-d8-4e-58-b3": 1,
		"00eb.d84e.58b3": 1, "4e58": 1, "joao_silva": 1, "%": 0, "_": 1, "100.64.10.21": 2, "' OR 1=1 --": 0, "\x00": 2, `\`: 0,
	} {
		code, raw := p.call("GET", "/cpes?q="+url.QueryEscape(q), nil)
		var r struct{ Total int64 }
		_ = json.Unmarshal(raw, &r)
		if code != 200 || r.Total != want {
			t.Errorf("busca %q: %d com %d, esperava %d", q, code, r.Total, want)
		}
	}
	if code, raw := p.call("GET", "/field/search?q=00-EB-D8-4E", nil); code != 200 || !strings.Contains(string(raw), "SN0001") || strings.Contains(string(raw), "SN0002") {
		t.Errorf("Modo Campo: %d %s", code, raw)
	}
	// Auditoria: a tela manda o código das ações cujo nome bate com o que foi digitado
	if code, raw := p.call("GET", "/audit?q=criou+o+primeiro&acts=setup.first_admin", nil); code != 200 || !strings.Contains(string(raw), "setup.first_admin") {
		t.Errorf("auditoria: %d %s", code, raw)
	}
}

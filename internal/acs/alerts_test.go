package acs_test

// Alertas, guarda de disco e sincronização em massa, com PostgreSQL e Redis de verdade (mesmas variáveis do
// integration_test.go).

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/api"
	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
	"github.com/Kallebe-Assis/ServerACS/internal/license"
	"github.com/Kallebe-Assis/ServerACS/internal/model"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
	"github.com/Kallebe-Assis/ServerACS/internal/worker"
)

func TestDiskGuardNext(t *testing.T) {
	cases := []struct {
		on   bool
		used float64
		want bool
	}{{false, 85, false}, {false, 85.1, true}, {true, 82, true}, {true, 80, true}, {true, 79.9, false}, {false, 50, false}}
	for _, c := range cases {
		if got := worker.DiskGuardNext(c.on, c.used); got != c.want {
			t.Errorf("DiskGuardNext(%v, %v) = %v", c.on, c.used, got)
		}
	}
}

func newCPE(t *testing.T, ctx context.Context, st *store.Store, serial, extra string, args ...any) string {
	t.Helper()
	var id string
	q := `INSERT INTO cpes(oui, serial_number, manufacturer, product_class, last_inform_at) VALUES('AA', $1, 'ZTE', 'F670L', now()) RETURNING id::text`
	if err := st.DB.QueryRow(ctx, q, serial).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if extra != "" {
		if _, err := st.DB.Exec(ctx, `UPDATE cpes SET `+extra+` WHERE id=$1`, append([]any{id}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func openAlerts(t *testing.T, ctx context.Context, st *store.Store) map[string]int {
	t.Helper()
	rows, err := st.DB.Query(ctx, `SELECT type || ':' || scope FROM alerts WHERE status='open'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		_ = rows.Scan(&k)
		out[k]++
	}
	return out
}

func TestAlerts(t *testing.T) {
	_, st, q, reg := env(t)
	ctx := context.Background()
	w := &worker.W{Q: q, St: st, Drivers: reg, N: 1, DiskUsage: func() (float64, error) { return 40, nil }}

	weak := newCPE(t, ctx, st, "S-WEAK", `rx_power=-29, status='critical_signal'`)
	hot := newCPE(t, ctx, st, "S-HOT", `rx_power=-20, temperature=75`)
	ok := newCPE(t, ctx, st, "S-OK", `rx_power=-19, temperature=45`)
	loop := newCPE(t, ctx, st, "S-LOOP", ``)
	for i := 0; i < 3; i++ {
		_, _ = st.DB.Exec(ctx, `INSERT INTO cpe_events(cpe_id, type, ts) VALUES($1, 'boot', now() - make_interval(mins => $2))`, loop, i*10)
	}
	// degradação: média de ontem -18, da última hora -22 (queda de 4 dB > 3)
	_, _ = st.DB.Exec(ctx, `SELECT qacs_metrics_partitions(30)`)
	_, _ = st.DB.Exec(ctx, `DO $$ BEGIN EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF cpe_metrics FOR VALUES FROM (%L) TO (%L)',
		'cpe_metrics_' || to_char(current_date - 1, 'YYYYMMDD'), current_date - 1, current_date); END $$`)
	_, _ = st.DB.Exec(ctx, `INSERT INTO cpe_metrics(cpe_id, ts, rx_power) VALUES ($1, now() - interval '24 hours', -18), ($1, now() - interval '10 minutes', -22)`, ok)

	w.Alerts(ctx, true)
	got := openAlerts(t, ctx, st)
	for _, k := range []string{"signal_critical:" + weak, "high_temperature:" + hot, "reboot_loop:" + loop, "signal_degradation:" + ok} {
		if got[k] != 1 {
			t.Fatalf("alerta %s não aberto: %v", k, got)
		}
	}
	if len(got) != 4 {
		t.Fatalf("alertas a mais: %v", got)
	}
	// rodar de novo não duplica
	w.Alerts(ctx, true)
	if n := len(openAlerts(t, ctx, st)); n != 4 {
		t.Fatalf("duplicou: %d", n)
	}

	// CPE offline: o sinal crítico continua aberto (sem leitura nova); voltando bom, fecha
	_, _ = st.DB.Exec(ctx, `UPDATE cpes SET status='offline' WHERE id=$1`, weak)
	w.Alerts(ctx, false)
	if openAlerts(t, ctx, st)["signal_critical:"+weak] != 1 {
		t.Fatal("sinal crítico não deveria fechar com a CPE offline")
	}
	_, _ = st.DB.Exec(ctx, `UPDATE cpes SET status='online', rx_power=-20 WHERE id=$1`, weak)
	// temperatura: 74 (limite 70, folga 2) ainda segura; 67 fecha
	_, _ = st.DB.Exec(ctx, `UPDATE cpes SET temperature=69 WHERE id=$1`, hot)
	w.Alerts(ctx, false)
	got = openAlerts(t, ctx, st)
	if got["signal_critical:"+weak] != 0 || got["high_temperature:"+hot] != 1 {
		t.Fatalf("depois de melhorar: %v", got)
	}
	_, _ = st.DB.Exec(ctx, `UPDATE cpes SET temperature=67 WHERE id=$1`, hot)
	_, _ = st.DB.Exec(ctx, `DELETE FROM cpe_events WHERE cpe_id=$1`, loop)
	w.Alerts(ctx, false)
	got = openAlerts(t, ctx, st)
	if got["high_temperature:"+hot] != 0 || got["reboot_loop:"+loop] != 0 {
		t.Fatalf("deveriam ter fechado: %v", got)
	}

	// regra desligada fecha o que estava aberto
	_, _ = st.DB.Exec(ctx, `UPDATE alert_rules SET enabled=false WHERE type='signal_degradation'`)
	w.Alerts(ctx, true)
	if openAlerts(t, ctx, st)["signal_degradation:"+ok] != 0 {
		t.Fatal("regra desligada deveria fechar o alerta")
	}

	// queda em massa: 3 CPEs offline na janela com limite 3 → um alerta só
	_, _ = st.DB.Exec(ctx, `UPDATE alert_rules SET threshold=3 WHERE type='mass_offline'`)
	ids := []string{newCPE(t, ctx, st, "M1", `status='offline'`), newCPE(t, ctx, st, "M2", `status='offline'`), newCPE(t, ctx, st, "M3", `status='offline'`)}
	for _, id := range ids {
		_, _ = st.DB.Exec(ctx, `INSERT INTO cpe_events(cpe_id, type) VALUES($1, 'offline')`, id)
	}
	w.Alerts(ctx, false)
	if openAlerts(t, ctx, st)["mass_offline:mass"] != 1 {
		t.Fatalf("queda em massa não aberta: %v", openAlerts(t, ctx, st))
	}
	// duas voltam (sobra 1 < 3/2) → fecha
	_, _ = st.DB.Exec(ctx, `UPDATE cpes SET status='online' WHERE id = ANY($1::uuid[])`, ids[:2])
	w.Alerts(ctx, false)
	if openAlerts(t, ctx, st)["mass_offline:mass"] != 0 {
		t.Fatal("queda em massa deveria fechar")
	}

	// guarda de disco: 90% liga (alerta + histórico pausado), 79% desliga
	w.DiskUsage = func() (float64, error) { return 90, nil }
	w.DiskGuard(ctx)
	if st.Get(ctx, store.KeyDiskGuard, "") != "1" || openAlerts(t, ctx, st)["disk_guard:disk"] != 1 {
		t.Fatal("guarda de disco não ligou")
	}
	var before, after int
	_ = st.DB.QueryRow(ctx, `SELECT count(*) FROM cpe_metrics`).Scan(&before)
	col, _ := json.Marshal(model.Collect{Dev: cwmp.DeviceID{OUI: "AA", SerialNumber: "S-OK", Manufacturer: "ZTE", ProductClass: "F670L"},
		DataModel: "tr098", TS: time.Now(), Params: []cwmp.ParameterValue{{Name: "InternetGatewayDevice.DeviceInfo.UpTime", Value: "10"}}})
	if err := w.Handle(ctx, "collect", col); err != nil {
		t.Fatal(err)
	}
	_ = st.DB.QueryRow(ctx, `SELECT count(*) FROM cpe_metrics`).Scan(&after)
	if after != before {
		t.Fatalf("com a guarda ligada não devia gravar histórico: %d → %d", before, after)
	}
	w.DiskUsage = func() (float64, error) { return 79, nil }
	w.DiskGuard(ctx)
	if st.Get(ctx, store.KeyDiskGuard, "") != "0" || openAlerts(t, ctx, st)["disk_guard:disk"] != 0 {
		t.Fatal("guarda de disco não desligou")
	}
}

func TestAlertsAPIAndBulkSync(t *testing.T) {
	cfg, st, q, reg := env(t)
	ctx := context.Background()
	cfg.SessionSecret = strings.Repeat("s", 40)
	a := &api.Server{Cfg: cfg, St: st, Q: q, Lic: license.New(cfg.DataDir, "test"), Drivers: reg}
	srv := httptest.NewServer(a.Handler())
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	cl := &http.Client{Jar: jar}
	call := func(method, path string, body any) (int, []byte) {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+"/api/v1"+path, rd)
		req.Header.Set("X-QACS", "1")
		res, err := cl.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return res.StatusCode, raw
	}
	if code, _ := call("POST", "/setup", map[string]string{"name": "Admin", "email": "admin@isp.test", "password": "senha-forte-1"}); code != 200 {
		t.Fatal("setup")
	}
	weak := newCPE(t, ctx, st, "A-WEAK", `rx_power=-30, status='critical_signal'`)
	for _, s := range []string{"B1", "B2", "B3"} {
		newCPE(t, ctx, st, s, `product_class='EX220'`)
	}
	(&worker.W{Q: q, St: st, Drivers: reg, DiskUsage: func() (float64, error) { return 10, nil }}).Alerts(ctx, false)

	code, raw := call("GET", "/alerts", nil)
	var list []map[string]any
	_ = json.Unmarshal(raw, &list)
	if code != 200 || len(list) != 1 || list[0]["cpe_id"] != weak || list[0]["serial_number"] != "A-WEAK" {
		t.Fatalf("lista de alertas %d %s", code, raw)
	}
	if code, raw := call("GET", "/alerts/summary", nil); code != 200 || !strings.Contains(string(raw), `"open":1`) {
		t.Fatalf("resumo %d %s", code, raw)
	}
	id := int(list[0]["id"].(float64))
	if code, _ := call("POST", "/alerts/"+itoa(id)+"/ack", nil); code != 200 {
		t.Fatal("reconhecer")
	}
	_, raw = call("GET", "/alerts", nil)
	if !strings.Contains(string(raw), `"ack_by": "Admin"`) {
		t.Fatalf("ack não gravado: %s", raw)
	}
	if code, _ := call("PUT", "/alert-rules/reboot_loop", map[string]any{"threshold": 1}); code != 400 {
		t.Fatal("limite fora da faixa deveria ser recusado")
	}
	if code, raw := call("PUT", "/alert-rules/reboot_loop", map[string]any{"threshold": 5, "window_min": 30}); code != 200 || !strings.Contains(string(raw), `"window_min":30`) {
		t.Fatalf("salvar regra %d %s", code, raw)
	}
	if m := a.Metrics(ctx); m["alerts_open"].(int64) != 1 || m["cpes_unlinked"].(int64) != 4 {
		t.Fatalf("métricas: %v", m)
	}

	// sincronização em massa pelo filtro da lista
	code, raw = call("POST", "/cpes/bulk-sync", map[string]string{"q": "ex220"})
	if code != 202 || !strings.Contains(string(raw), `"created":3`) {
		t.Fatalf("bulk %d %s", code, raw)
	}
	code, raw = call("POST", "/cpes/bulk-sync", map[string]string{"q": "ex220"})
	if code != 202 || !strings.Contains(string(raw), `"created":0`) || !strings.Contains(string(raw), `"already_queued":3`) {
		t.Fatalf("bulk repetido %d %s", code, raw)
	}
	if code, _ := call("POST", "/cpes/bulk-sync", map[string]string{"q": "nada-disso"}); code != 400 {
		t.Fatal("filtro vazio deveria ser 400")
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

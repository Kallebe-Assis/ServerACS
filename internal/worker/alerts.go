package worker

// Alertas da v1 (roteiro §10.4) e guarda de disco (§13.3).
//
// Um alerta é aberto quando a condição aparece e fechado sozinho quando ela some (com folga, para não piscar).
// Enquanto aberto, só atualiza last_seen_at e o detalhe. Reconhecer (painel) não fecha: só marca quem viu.
// A avaliação roda a cada minuto, num único worker por vez (trava no banco); a degradação de sinal, que lê o
// histórico, roda a cada 15 minutos.

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Kallebe-Assis/ServerACS/internal/store"
	"github.com/Kallebe-Assis/ServerACS/internal/system"
)

const alertsLock = 7547_0003

// Rule é uma regra de alerta (tabela alert_rules).
type Rule struct {
	Type      string  `json:"type"`
	Enabled   bool    `json:"enabled"`
	Threshold float64 `json:"threshold"`
	WindowMin int     `json:"window_min"`
}

// Rules lê as regras.
func Rules(ctx context.Context, db *pgxpool.Pool) (map[string]Rule, error) {
	rows, err := db.Query(ctx, `SELECT type, enabled, threshold, window_min FROM alert_rules`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Rule{}
	for rows.Next() {
		var r Rule
		var th float32
		if err := rows.Scan(&r.Type, &r.Enabled, &th, &r.WindowMin); err != nil {
			return nil, err
		}
		r.Threshold = float64(th)
		out[r.Type] = r
	}
	return out, rows.Err()
}

// perCPE descreve um alerta por CPE: openSQL devolve (id, title, detail) das CPEs com a condição; stillSQL, as
// que ainda a mantêm (folga para fechar); onlineOnly impede fechar enquanto a CPE está offline (sem leitura nova).
type perCPE struct {
	typ, severity     string
	openSQL, stillSQL string
	args              []any
	onlineOnly        bool
}

func (w *W) syncPerCPE(ctx context.Context, a perCPE) error {
	if _, err := w.St.DB.Exec(ctx, `INSERT INTO alerts(type, scope, cpe_id, severity, title, detail)
		SELECT '`+a.typ+`', c.id::text, c.id, '`+a.severity+`', c.title, c.detail FROM (`+a.openSQL+`) c
		ON CONFLICT (type, scope) WHERE status = 'open' DO UPDATE SET last_seen_at = now(), title = EXCLUDED.title, detail = EXCLUDED.detail`,
		a.args...); err != nil {
		return fmt.Errorf("%s (abrir): %w", a.typ, err)
	}
	still := a.stillSQL
	if still == "" {
		still = a.openSQL
	}
	online := ""
	if a.onlineOnly {
		online = ` AND EXISTS (SELECT 1 FROM cpes x WHERE x.id = a.cpe_id AND x.status <> 'offline')`
	}
	if _, err := w.St.DB.Exec(ctx, `UPDATE alerts a SET status = 'closed', closed_at = now()
		WHERE a.type = '`+a.typ+`' AND a.status = 'open'
		AND NOT EXISTS (SELECT 1 FROM (`+still+`) c WHERE c.id = a.cpe_id)`+online, a.args...); err != nil {
		return fmt.Errorf("%s (fechar): %w", a.typ, err)
	}
	return nil
}

// closeAll fecha os alertas abertos de um tipo (regra desligada).
func (w *W) closeAll(ctx context.Context, typ string) {
	_, _ = w.St.DB.Exec(ctx, `UPDATE alerts SET status='closed', closed_at=now() WHERE type=$1 AND status='open'`, typ)
}

// Alerts avalia as regras (exportado para os testes). withHistory inclui a degradação de sinal.
func (w *W) Alerts(ctx context.Context, withHistory bool) {
	conn, err := w.St.DB.Acquire(ctx)
	if err != nil {
		return
	}
	defer conn.Release()
	var got bool
	if conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, alertsLock).Scan(&got) != nil || !got {
		return
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, alertsLock) //nolint:errcheck

	rules, err := Rules(ctx, w.St.DB)
	if err != nil {
		log.Printf("alertas: regras: %v", err)
		return
	}
	crit := w.St.GetFloat(ctx, store.KeySignalCritical, store.DefaultSignalCrit)
	var jobs []perCPE
	if r := rules["signal_critical"]; r.Enabled {
		q := `SELECT id, 'Sinal crítico: ' || to_char(rx_power, 'FM990.00') || ' dBm' AS title,
				jsonb_build_object('rx_power', round(rx_power::numeric, 2), 'min', $1::float8, 'max', $2::float8) AS detail
			FROM cpes WHERE status <> 'offline' AND rx_power IS NOT NULL AND (rx_power < $1 OR rx_power > $2)`
		jobs = append(jobs, perCPE{typ: "signal_critical", severity: "critical", openSQL: q, args: []any{crit, r.Threshold}, onlineOnly: true})
	} else {
		w.closeAll(ctx, "signal_critical")
	}
	if r := rules["high_temperature"]; r.Enabled {
		open := `SELECT id, 'Temperatura alta: ' || to_char(temperature, 'FM990.0') || ' °C' AS title,
				jsonb_build_object('temperature', round(temperature::numeric, 1), 'limit', $1::float8) AS detail
			FROM cpes WHERE status <> 'offline' AND temperature > $1`
		still := `SELECT id FROM cpes WHERE temperature > $1 - 2`
		jobs = append(jobs, perCPE{typ: "high_temperature", severity: "warning", openSQL: open, stillSQL: still, args: []any{r.Threshold}, onlineOnly: true})
	} else {
		w.closeAll(ctx, "high_temperature")
	}
	if r := rules["reboot_loop"]; r.Enabled && r.WindowMin > 0 {
		open := `SELECT cpe_id AS id, count(*) || ' reinícios em ' || $2::int || ' min' AS title,
				jsonb_build_object('boots', count(*), 'window_min', $2::int) AS detail
			FROM cpe_events WHERE type = 'boot' AND ts > now() - make_interval(mins => $2::int) GROUP BY cpe_id HAVING count(*) >= $1`
		still := `SELECT cpe_id AS id FROM cpe_events WHERE type = 'boot' AND ts > now() - make_interval(mins => $2::int) AND $1::float8 IS NOT NULL GROUP BY cpe_id`
		jobs = append(jobs, perCPE{typ: "reboot_loop", severity: "warning", openSQL: open, stillSQL: still, args: []any{r.Threshold, r.WindowMin}})
	} else {
		w.closeAll(ctx, "reboot_loop")
	}
	if withHistory {
		if r := rules["signal_degradation"]; r.Enabled && r.WindowMin >= 120 {
			// média da última hora × média de uma janela de 2 h centrada em "window_min atrás"
			base := `WITH n AS (SELECT cpe_id, avg(rx_power) v FROM cpe_metrics WHERE ts > now() - interval '1 hour' AND rx_power IS NOT NULL GROUP BY cpe_id),
				o AS (SELECT cpe_id, avg(rx_power) v FROM cpe_metrics WHERE ts BETWEEN now() - make_interval(mins => $2::int + 60)
					AND now() - make_interval(mins => $2::int - 60) AND rx_power IS NOT NULL GROUP BY cpe_id)`
			open := base + ` SELECT n.cpe_id AS id, 'Sinal caiu ' || to_char(o.v - n.v, 'FM990.0') || ' dB' AS title,
					jsonb_build_object('before', round(o.v::numeric, 2), 'now', round(n.v::numeric, 2), 'drop', round((o.v - n.v)::numeric, 2),
						'window_min', $2::int) AS detail
				FROM n JOIN o USING (cpe_id) WHERE o.v - n.v >= $1`
			still := base + ` SELECT n.cpe_id AS id FROM n JOIN o USING (cpe_id) WHERE o.v - n.v >= $1 - 1`
			jobs = append(jobs, perCPE{typ: "signal_degradation", severity: "warning", openSQL: open, stillSQL: still, args: []any{r.Threshold, r.WindowMin}, onlineOnly: true})
		} else if !r.Enabled {
			w.closeAll(ctx, "signal_degradation")
		}
	}
	for _, j := range jobs {
		if err := w.syncPerCPE(ctx, j); err != nil {
			log.Printf("alertas: %v", err)
		}
	}
	if r := rules["mass_offline"]; r.Enabled && r.WindowMin > 0 {
		w.massOffline(ctx, r)
	} else {
		w.closeAll(ctx, "mass_offline")
	}
}

// massOffline: muitas CPEs pararam de informar na mesma janela → UM alerta agrupado, não um por CPE. Fica aberto
// enquanto pelo menos metade do limite dessas CPEs continua offline.
func (w *W) massOffline(ctx context.Context, r Rule) {
	var openID int64
	var since time.Time
	err := w.St.DB.QueryRow(ctx, `SELECT id, opened_at - make_interval(mins => $1) FROM alerts WHERE type='mass_offline' AND status='open'`, r.WindowMin).
		Scan(&openID, &since)
	if err != nil {
		since = time.Time{}
		openID = 0
	}
	countSince := func(t0 string, args ...any) (int, []string) {
		var n int
		var ids []string
		_ = w.St.DB.QueryRow(ctx, `SELECT count(*), COALESCE((array_agg(id::text ORDER BY id))[1:50], '{}') FROM (
				SELECT DISTINCT e.cpe_id AS id FROM cpe_events e JOIN cpes c ON c.id = e.cpe_id
				WHERE e.type = 'offline' AND e.ts > `+t0+` AND c.status = 'offline') x`, args...).Scan(&n, &ids)
		return n, ids
	}
	if openID == 0 {
		n, ids := countSince(`now() - make_interval(mins => $1)`, r.WindowMin)
		if float64(n) < r.Threshold {
			return
		}
		title := "Queda em massa: " + strconv.Itoa(n) + " CPEs pararam de informar"
		_, err := w.St.DB.Exec(ctx, `INSERT INTO alerts(type, scope, severity, title, detail) VALUES('mass_offline','mass','critical',$1,
			jsonb_build_object('count', $2::int, 'cpe_ids', $3::text[], 'window_min', $4::int))
			ON CONFLICT (type, scope) WHERE status='open' DO NOTHING`, title, n, ids, r.WindowMin)
		if err != nil {
			log.Printf("alertas: queda em massa: %v", err)
		}
		return
	}
	n, ids := countSince(`$1`, since)
	if float64(n) < r.Threshold/2 {
		_, _ = w.St.DB.Exec(ctx, `UPDATE alerts SET status='closed', closed_at=now() WHERE id=$1`, openID)
		return
	}
	_, _ = w.St.DB.Exec(ctx, `UPDATE alerts SET last_seen_at=now(), title=$2,
		detail = detail || jsonb_build_object('count', $3::int, 'cpe_ids', $4::text[]) WHERE id=$1`,
		openID, "Queda em massa: "+strconv.Itoa(n)+" CPEs sem informar", n, ids)
}

// ---- guarda de disco (§13.3): acima de 85% de uso para de gravar histórico; volta abaixo de 80% ----

// DiskGuardNext aplica a histerese da guarda de disco.
func DiskGuardNext(on bool, usedPct float64) bool {
	if on {
		return usedPct >= 80
	}
	return usedPct > 85
}

func (w *W) diskUsedPct() (float64, error) {
	if w.DiskUsage != nil {
		return w.DiskUsage()
	}
	path := w.DiskPath
	if path == "" {
		path = "/"
	}
	t, f, err := system.Disk(path)
	if err != nil || t == 0 {
		return 0, err
	}
	return float64(t-f) * 100 / float64(t), nil
}

// DiskGuard confere o disco e liga/desliga a guarda (exportado para os testes).
func (w *W) DiskGuard(ctx context.Context) {
	used, err := w.diskUsedPct()
	if err != nil {
		return
	}
	prev := w.St.Get(ctx, store.KeyDiskGuard, "0") == "1"
	on := DiskGuardNext(prev, used)
	w.guard.Store(on)
	if on == prev {
		return
	}
	pct := strconv.FormatFloat(used, 'f', 1, 64)
	if on {
		_ = w.St.Set(ctx, store.KeyDiskGuard, "1")
		log.Printf("guarda de disco LIGADA: %s%% usado; histórico de métricas pausado", pct)
		_, _ = w.St.DB.Exec(ctx, `INSERT INTO alerts(type, scope, severity, title, detail) VALUES('disk_guard','disk','critical',
			'Histórico pausado: disco com ' || $1 || '% de uso', jsonb_build_object('used_pct', $1::float8))
			ON CONFLICT (type, scope) WHERE status='open' DO NOTHING`, pct)
	} else {
		_ = w.St.Set(ctx, store.KeyDiskGuard, "0")
		log.Printf("guarda de disco desligada: %s%% usado; histórico de métricas voltou", pct)
		_, _ = w.St.DB.Exec(ctx, `UPDATE alerts SET status='closed', closed_at=now() WHERE type='disk_guard' AND status='open'`)
	}
	w.St.Audit(ctx, "system", "sistema", "", "system.disk_guard", nil, map[string]any{"on": on, "used_pct": used}, "success", "")
}

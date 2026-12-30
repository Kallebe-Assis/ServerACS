package api

// Alertas (roteiro §10.4, §15.6) e sincronização em massa (§11).

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Kallebe-Assis/ServerACS/internal/acs"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
	"github.com/Kallebe-Assis/ServerACS/internal/worker"
)

// AlertTypes: tipos conhecidos (a tela mostra nesta ordem).
var AlertTypes = []string{"signal_critical", "signal_degradation", "reboot_loop", "mass_offline", "high_temperature", "disk_guard"}

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	status := q.Get("status")
	if status != "closed" {
		status = "open"
	}
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	typ := q.Get("type")
	order := "a.severity = 'critical' DESC, a.opened_at DESC"
	if status == "closed" {
		order = "a.closed_at DESC"
	}
	s.jsonRows(w, r, `SELECT a.id, a.type, a.severity, a.status, a.title, a.detail, a.opened_at, a.last_seen_at, a.closed_at, a.ack_by, a.ack_at,
			a.cpe_id, c.serial_number, c.manufacturer, c.product_class, c.pppoe_username, sb.name AS subscriber_name
		FROM alerts a LEFT JOIN cpes c ON c.id = a.cpe_id LEFT JOIN subscribers sb ON sb.id = c.subscriber_id
		WHERE a.status = $1 AND ($2 = '' OR a.type = $2) AND ($4 = '' OR a.cpe_id::text = $4)
		ORDER BY `+order+` LIMIT 100 OFFSET $3`, status, typ, (page-1)*100, q.Get("cpe"))
}

// alertSummary: número de alertas abertos e a guarda de disco (menu lateral e aviso no topo).
func (s *Server) alertSummary(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var open, critical int64
	_ = s.St.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE severity='critical') FROM alerts WHERE status='open'`).Scan(&open, &critical)
	writeJSON(w, http.StatusOK, map[string]any{"open": open, "critical": critical,
		"disk_guard": s.St.Get(ctx, store.KeyDiskGuard, "0") == "1"})
}

func (s *Server) ackAlert(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	u := userOf(r)
	tag, err := s.St.DB.Exec(r.Context(), `UPDATE alerts SET ack_by=$2, ack_at=now() WHERE id=$1 AND status='open'`, id, u.Name)
	if err != nil || tag.RowsAffected() == 0 {
		fail(w, 404, "not_found", "Alerta aberto não encontrado.")
		return
	}
	s.audit(r, "alert.ack", nil, map[string]int64{"id": id}, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) listAlertRules(w http.ResponseWriter, r *http.Request) {
	rules, err := worker.Rules(r.Context(), s.St.DB)
	if err != nil {
		fail(w, 500, "db", "Erro ao ler as regras.")
		return
	}
	out := []worker.Rule{}
	for _, t := range AlertTypes {
		if x, ok := rules[t]; ok {
			out = append(out, x)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": out,
		"signal_critical_dbm": s.St.GetFloat(r.Context(), store.KeySignalCritical, store.DefaultSignalCrit)})
}

// ruleLimits: faixa aceita para threshold e window_min de cada tipo.
var ruleLimits = map[string][4]float64{ // thMin, thMax, winMin, winMax
	"signal_critical":    {-20, 5, 0, 0},
	"signal_degradation": {0.5, 20, 120, 7 * 1440},
	"reboot_loop":        {2, 100, 10, 1440},
	"mass_offline":       {2, 100000, 2, 120},
	"high_temperature":   {40, 120, 0, 0},
}

func (s *Server) putAlertRule(w http.ResponseWriter, r *http.Request) {
	typ := chi.URLParam(r, "type")
	lim, ok := ruleLimits[typ]
	if !ok {
		fail(w, 404, "not_found", "Regra não encontrada.")
		return
	}
	var in struct {
		Enabled   *bool    `json:"enabled"`
		Threshold *float64 `json:"threshold"`
		WindowMin *int     `json:"window_min"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	if in.Threshold != nil && (*in.Threshold < lim[0] || *in.Threshold > lim[1]) {
		fail(w, 400, "bad_request", "Limite fora da faixa aceita ("+strconv.FormatFloat(lim[0], 'f', -1, 64)+" a "+strconv.FormatFloat(lim[1], 'f', -1, 64)+").")
		return
	}
	if in.WindowMin != nil && lim[3] > 0 && (float64(*in.WindowMin) < lim[2] || float64(*in.WindowMin) > lim[3]) {
		fail(w, 400, "bad_request", "Janela fora da faixa aceita ("+strconv.Itoa(int(lim[2]))+" a "+strconv.Itoa(int(lim[3]))+" min).")
		return
	}
	_, err := s.St.DB.Exec(r.Context(), `UPDATE alert_rules SET enabled=COALESCE($2,enabled), threshold=COALESCE($3,threshold),
		window_min=COALESCE($4,window_min), updated_at=now() WHERE type=$1`, typ, in.Enabled, in.Threshold, in.WindowMin)
	if err != nil {
		logErr("putAlertRule", err)
		fail(w, 500, "db", "Não consegui salvar.")
		return
	}
	s.audit(r, "alert.rule", nil, map[string]any{"type": typ, "enabled": in.Enabled, "threshold": in.Threshold, "window_min": in.WindowMin}, "success", "")
	s.listAlertRules(w, r)
}

// ---- sincronização em massa ----

// BulkSyncMax: máximo de CPEs por pedido (roteiro §11).
const BulkSyncMax = 500

// bulkSync cria "Sincronizar agora" para as CPEs do filtro da lista (mesma busca e situação) e chama as que têm
// credenciais de Connection Request em ritmo limitado, em segundo plano. As outras sincronizam no próximo informe.
func (s *Server) bulkSync(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Q      string `json:"q"`
		Status string `json:"status"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	ctx := r.Context()
	cond, args := cpeFilter(strings.TrimSpace(in.Q), in.Status, userOf(r).ID)
	var total int64
	if err := s.St.DB.QueryRow(ctx, `SELECT count(*) FROM cpes c LEFT JOIN subscribers sb ON sb.id=c.subscriber_id WHERE `+cond, args...).Scan(&total); err != nil {
		logErr("bulkSync", err)
		fail(w, 500, "db", "Erro ao contar as CPEs.")
		return
	}
	if total == 0 {
		fail(w, 400, "bad_request", "Nenhuma CPE no filtro.")
		return
	}
	if total > BulkSyncMax {
		fail(w, 400, "too_many", "O filtro tem "+strconv.FormatInt(total, 10)+" CPEs; o máximo por vez é "+strconv.Itoa(BulkSyncMax)+". Refine a busca.")
		return
	}
	u := userOf(r)
	args = append(args, u.Name)
	rows, err := s.St.DB.Query(ctx, `INSERT INTO cpe_tasks(cpe_id, type, requested_by, expires_at)
		SELECT c.id, 'sync', $`+strconv.Itoa(len(args))+`, now() + interval '30 minutes'
		FROM cpes c LEFT JOIN subscribers sb ON sb.id=c.subscriber_id
		WHERE `+cond+` AND NOT EXISTS (SELECT 1 FROM cpe_blocks b WHERE b.serial=upper(c.serial_number)) AND NOT EXISTS (SELECT 1 FROM cpe_tasks t WHERE t.cpe_id=c.id AND t.type='sync' AND t.status IN ('queued','running'))
		RETURNING cpe_id::text`, args...)
	if err != nil {
		logErr("bulkSync", err)
		fail(w, 500, "db", "Não consegui criar as ações.")
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	must(rows.Err())
	s.audit(r, "cpe.task.sync_bulk", nil, map[string]any{"q": in.Q, "status": in.Status, "matched": total, "created": len(ids)}, "success", "")
	if len(ids) > 0 && s.Q != nil {
		go s.pokeMany(ids)
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"matched": total, "created": len(ids), "already_queued": total - int64(len(ids)),
		"message": "Na fila: " + strconv.Itoa(len(ids)) + ". As que têm Connection Request são chamadas agora, aos poucos; as outras sincronizam no próximo informe."})
}

// pokeMany faz Connection Request em até 5 CPEs ao mesmo tempo, no máximo ~10 por segundo.
func (s *Server) pokeMany(ids []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	sem := make(chan struct{}, 5)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var wg sync.WaitGroup
	ok, failed := 0, 0
	var mu sync.Mutex
	for _, id := range ids {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		var crURL, crUser string
		var crPass []byte
		if s.St.DB.QueryRow(ctx, `SELECT connection_request_url, conn_req_user, conn_req_pass_enc FROM cpes WHERE id=$1 AND NOT EXISTS (SELECT 1 FROM cpe_blocks b WHERE b.serial=upper(serial_number))`, id).Scan(&crURL, &crUser, &crPass) != nil ||
			crURL == "" || crUser == "" || len(crPass) == 0 {
			continue
		}
		pass, err := s.St.Box.OpenString(crPass)
		if err != nil {
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(id string) {
			defer func() { <-sem; wg.Done() }()
			cctx, c := context.WithTimeout(ctx, 10*time.Second)
			defer c()
			err := acs.ConnectionRequest(cctx, crURL, crUser, pass, s.Cfg.Networks())
			mu.Lock()
			if err != nil {
				failed++
			} else {
				ok++
			}
			mu.Unlock()
			if err != nil && strings.Contains(err.Error(), "recusou as credenciais") {
				_, _ = s.St.DB.Exec(ctx, `UPDATE cpes SET conn_req_state='' WHERE id=$1`, id)
			}
		}(id)
	}
	wg.Wait()
	log.Printf("api: sincronização em massa: %d chamadas atendidas, %d sem resposta (rodam no próximo informe)", ok, failed)
}

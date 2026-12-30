package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Kallebe-Assis/ServerACS/internal/acs"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)

func cpeID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		fail(w, 404, "not_found", "CPE não encontrada.")
		return "", false
	}
	return id, true
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	out := s.Metrics(ctx)
	var sem, informed24 int64
	must(s.St.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE subscriber_id IS NULL), count(*) FILTER (WHERE last_inform_at > now() - interval '24 hours') FROM cpes`).Scan(&sem, &informed24))
	out["cpes_unlinked"], out["cpes_informed_24h"] = sem, informed24
	rows, err := s.St.DB.Query(ctx, `SELECT max(manufacturer), count(*) FROM cpes GROUP BY lower(trim(manufacturer)) ORDER BY 2 DESC LIMIT 10`)
	if err == nil {
		var by []map[string]any
		for rows.Next() {
			var m string
			var n int64
			if rows.Scan(&m, &n) == nil {
				by = append(by, map[string]any{"manufacturer": m, "count": n})
			}
		}
		rows.Close()
		must(rows.Err())
		out["by_manufacturer"] = by
	}
	var none, good, warn, bad int64
	crit, att := s.St.GetFloat(ctx, store.KeySignalCritical, -27), s.St.GetFloat(ctx, store.KeySignalWarning, -25)
	if s.St.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE rx_power IS NULL), count(*) FILTER (WHERE rx_power >= $2),
		count(*) FILTER (WHERE rx_power >= $1 AND rx_power < $2), count(*) FILTER (WHERE rx_power < $1) FROM cpes WHERE status <> 'offline'`, crit, att).Scan(&none, &good, &warn, &bad) == nil {
		out["signal"] = map[string]any{"none": none, "good": good, "warning": warn, "critical": bad, "critical_dbm": crit, "warning_dbm": att}
	}
	var alerts []byte
	if s.St.DB.QueryRow(ctx, `SELECT COALESCE(jsonb_agg(to_jsonb(x)), '[]'::jsonb) FROM (
		SELECT a.id, a.type, a.severity, a.title, a.opened_at, a.cpe_id, c.serial_number FROM alerts a LEFT JOIN cpes c ON c.id=a.cpe_id
		WHERE a.status='open' ORDER BY a.severity='critical' DESC, a.opened_at DESC LIMIT 8) x`).Scan(&alerts) == nil {
		out["alerts"] = json.RawMessage(alerts)
	}
	writeJSON(w, http.StatusOK, out)
}

type cpeRow struct {
	ID             string     `json:"id"`
	Serial         string     `json:"serial_number"`
	OUI            string     `json:"oui"`
	Manufacturer   string     `json:"manufacturer"`
	ProductClass   string     `json:"product_class"`
	Software       string     `json:"software_version"`
	PPPoE          string     `json:"pppoe_username"`
	SubscriberName string     `json:"subscriber_name"`
	Status         string     `json:"status"`
	RxPower        *float32   `json:"rx_power"`
	RemoteIP       *string    `json:"remote_ip"`
	LastInform     *time.Time `json:"last_inform_at"`
	Driver         string     `json:"driver_slug"`
	FirstSeen      time.Time  `json:"first_seen_at"`
	Favorite       bool       `json:"favorite"`
}

// cpeFilter: condição SQL da lista de CPEs (tabela c, assinante sb) pela busca e pela situação. Usada pela lista e
// pela sincronização em massa (as duas veem as mesmas CPEs).
func cpeFilter(q, status string, userID int64) (string, []any) {
	where := []string{"true"}
	args := []any{}
	if q != "" {
		var c string
		c, args = searchCPE(q, args)
		where = append(where, c)
	}
	switch status {
	case "online", "offline", "critical_signal":
		args = append(args, status)
		where = append(where, "c.status = $"+strconv.Itoa(len(args)))
	case "unlinked":
		where = append(where, "c.subscriber_id IS NULL")
	case "favorite":
		args = append(args, userID)
		where = append(where, "EXISTS (SELECT 1 FROM user_favorites f WHERE f.cpe_id=c.id AND f.user_id=$"+strconv.Itoa(len(args))+")")
	case "generic":
		where = append(where, "c.driver_slug LIKE 'generic-%'")
	}
	return strings.Join(where, " AND "), args
}

// cpeSort: colunas por onde a lista pode ser ordenada (só estas; o valor vem da URL).
var cpeSort = map[string]string{
	"status": "c.status", "serial": "c.serial_number", "model": "lower(c.manufacturer || ' ' || c.product_class)",
	"pppoe": "NULLIF(c.pppoe_username,'')", "subscriber": "NULLIF(lower(sb.name),'')", "rx": "c.rx_power",
	"ip": "c.remote_ip", "inform": "c.last_inform_at",
}

func cpeOrder(sort, dir string) string {
	col, ok := cpeSort[sort]
	if !ok {
		return "c.last_inform_at DESC NULLS LAST, c.id"
	}
	if dir != "desc" {
		dir = "asc"
	}
	return col + " " + dir + " NULLS LAST, c.id"
}

func (s *Server) listCPEs(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	const per = 50
	cond, args := cpeFilter(strings.TrimSpace(r.URL.Query().Get("q")), r.URL.Query().Get("status"), userOf(r).ID)
	var total int64
	must(s.St.DB.QueryRow(r.Context(), `SELECT count(*) FROM cpes c LEFT JOIN subscribers sb ON sb.id=c.subscriber_id WHERE `+cond, args...).Scan(&total))
	args = append(args, userOf(r).ID, per, (page-1)*per)
	rows, err := s.St.DB.Query(r.Context(), `SELECT c.id::text, c.serial_number, c.oui, c.manufacturer, c.product_class, c.software_version,
			c.pppoe_username, COALESCE(sb.name,''), c.status, c.rx_power, host(c.remote_ip), c.last_inform_at, c.driver_slug, c.first_seen_at,
			EXISTS (SELECT 1 FROM user_favorites f WHERE f.cpe_id=c.id AND f.user_id=$`+strconv.Itoa(len(args)-2)+`)
		FROM cpes c LEFT JOIN subscribers sb ON sb.id=c.subscriber_id WHERE `+cond+`
		ORDER BY `+cpeOrder(r.URL.Query().Get("sort"), r.URL.Query().Get("dir"))+` LIMIT $`+strconv.Itoa(len(args)-1)+` OFFSET $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		logErr("listCPEs", err)
		fail(w, 500, "db", "Erro ao listar.")
		return
	}
	defer rows.Close()
	list := []cpeRow{}
	for rows.Next() {
		var c cpeRow
		if err := rows.Scan(&c.ID, &c.Serial, &c.OUI, &c.Manufacturer, &c.ProductClass, &c.Software, &c.PPPoE, &c.SubscriberName,
			&c.Status, &c.RxPower, &c.RemoteIP, &c.LastInform, &c.Driver, &c.FirstSeen, &c.Favorite); err == nil {
			list = append(list, c)
		}
	}
	must(rows.Err()) // conexão caída no meio não pode parecer lista vazia
	writeJSON(w, http.StatusOK, map[string]any{"items": list, "total": total, "page": page, "per_page": per})
}

func (s *Server) getCPE(w http.ResponseWriter, r *http.Request) {
	id, ok := cpeID(w, r)
	if !ok {
		return
	}
	var raw []byte
	err := s.St.DB.QueryRow(r.Context(), `SELECT to_jsonb(x) FROM (
		SELECT c.id, c.serial_number, c.oui, c.manufacturer, c.product_class, c.hardware_version, c.software_version, c.data_model,
			c.driver_slug, c.mac_wan, c.pppoe_username, c.pppoe_base, c.pppoe_status, c.pppoe_uptime_s, c.subscriber_id, c.link_source,
			host(c.remote_ip) AS remote_ip, host(c.cgnat_ip) AS wan_ip, c.ipv6_prefix, c.connection_request_url, c.conn_req_user,
			c.conn_req_state, c.inform_interval_s, c.desired_interval_s, c.interval_state, c.rx_power, c.tx_power, c.temperature,
			c.uptime_s, c.wifi, c.resources, c.last_inform_at, c.last_boot_at, c.last_events, c.status, c.first_seen_at, c.updated_at, c.notes,
			sb.name AS subscriber_name, sb.code AS subscriber_code,
			EXISTS (SELECT 1 FROM user_favorites f WHERE f.cpe_id=c.id AND f.user_id=$2) AS favorite,
			EXISTS (SELECT 1 FROM cpe_blocks b WHERE b.serial=upper(c.serial_number)) AS blocked
		FROM cpes c LEFT JOIN subscribers sb ON sb.id=c.subscriber_id WHERE c.id=$1) x`, id, userOf(r).ID).Scan(&raw)
	if err != nil {
		if !isNoRows(err) {
			logErr("getCPE", err)
		}
		fail(w, 404, "not_found", "CPE não encontrada.")
		return
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if d := s.Drivers.Get(out["driver_slug"].(string)); d != nil {
		out["driver"] = map[string]string{"slug": d.Slug, "name": d.Name, "status": d.Status}
	}
	writeJSON(w, http.StatusOK, out)
}

// setFavorite marca ou desmarca a CPE como favorita do usuário.
func (s *Server) setFavorite(on bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := cpeID(w, r)
		if !ok {
			return
		}
		q := `DELETE FROM user_favorites WHERE user_id=$1 AND cpe_id=$2::uuid`
		if on {
			q = `INSERT INTO user_favorites(user_id,cpe_id) SELECT $1, id FROM cpes WHERE id=$2::uuid ON CONFLICT DO NOTHING`
		}
		if _, err := s.St.DB.Exec(r.Context(), q, userOf(r).ID, id); err != nil {
			logErr("setFavorite", err)
			fail(w, 500, "db", "Não consegui gravar o favorito.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"favorite": on})
	}
}

func (s *Server) cpeMetrics(w http.ResponseWriter, r *http.Request) {
	id, ok := cpeID(w, r)
	if !ok {
		return
	}
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	if hours <= 0 || hours > 24*30 {
		hours = 24
	}
	rows, err := s.St.DB.Query(r.Context(), `SELECT ts, rx_power, tx_power, temperature, uptime_s, pppoe_up, wifi_clients_24, wifi_clients_5,
			hosts_total, cpu_pct, mem_pct, wan_rx_bytes, wan_tx_bytes
		FROM cpe_metrics WHERE cpe_id=$1 AND ts > now() - make_interval(hours => $2) ORDER BY ts LIMIT 20000`, id, hours)
	if err != nil {
		logErr("cpeMetrics", err)
		fail(w, 500, "db", "Erro ao ler o histórico.")
		return
	}
	defer rows.Close()
	type pt struct {
		TS    time.Time `json:"ts"`
		Rx    *float32  `json:"rx_power"`
		Tx    *float32  `json:"tx_power"`
		Temp  *float32  `json:"temperature"`
		Up    *int64    `json:"uptime_s"`
		PPP   *bool     `json:"pppoe_up"`
		W24   *int16    `json:"wifi_clients_24"`
		W5    *int16    `json:"wifi_clients_5"`
		Hosts *int16    `json:"hosts_total"`
		CPU   *float32  `json:"cpu_pct"`
		Mem   *float32  `json:"mem_pct"`
		RxB   *int64    `json:"wan_rx_bytes"`
		TxB   *int64    `json:"wan_tx_bytes"`
	}
	out := []pt{}
	for rows.Next() {
		var p pt
		if rows.Scan(&p.TS, &p.Rx, &p.Tx, &p.Temp, &p.Up, &p.PPP, &p.W24, &p.W5, &p.Hosts, &p.CPU, &p.Mem, &p.RxB, &p.TxB) == nil {
			out = append(out, p)
		}
	}
	must(rows.Err())
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) jsonRows(w http.ResponseWriter, r *http.Request, q string, args ...any) {
	var raw []byte
	err := s.St.DB.QueryRow(r.Context(), `SELECT COALESCE(jsonb_agg(to_jsonb(x)), '[]'::jsonb) FROM (`+q+`) x`, args...).Scan(&raw)
	if err != nil {
		logErr("jsonRows", err)
		fail(w, 500, "db", "Erro ao consultar.")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(raw)
}

func (s *Server) cpeEvents(w http.ResponseWriter, r *http.Request) {
	if id, ok := cpeID(w, r); ok {
		s.jsonRows(w, r, `SELECT id, ts, type, detail FROM cpe_events WHERE cpe_id=$1 ORDER BY ts DESC LIMIT 200`, id)
	}
}

func (s *Server) cpeHosts(w http.ResponseWriter, r *http.Request) {
	if id, ok := cpeID(w, r); ok {
		s.jsonRows(w, r, `SELECT mac, hostname, ip, interface, rssi_dbm, active, first_seen_at, last_seen_at FROM cpe_hosts
			WHERE cpe_id=$1 ORDER BY active DESC, last_seen_at DESC LIMIT 500`, id)
	}
}

func (s *Server) cpeTasks(w http.ResponseWriter, r *http.Request) {
	if id, ok := cpeID(w, r); ok {
		s.jsonRows(w, r, `SELECT id, type, params, status, result, error_code, requested_by, created_at, finished_at, expires_at
			FROM cpe_tasks WHERE cpe_id=$1 ORDER BY id DESC LIMIT 50`, id)
	}
}

// cpeParams: valores padronizados da última coleta (a árvore completa da CPE fica para a fase 2).
func (s *Server) cpeParams(w http.ResponseWriter, r *http.Request) {
	if id, ok := cpeID(w, r); ok {
		var raw []byte
		if err := s.St.DB.QueryRow(r.Context(), `SELECT COALESCE(params,'{}'::jsonb) FROM cpes WHERE id=$1`, id).Scan(&raw); err != nil {
			fail(w, 404, "not_found", "CPE não encontrada.")
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(raw)
	}
}

var taskPerm = map[string]string{"sync": "cpes.sync", "reboot": "cpes.reboot", "ping": "cpes.diagnostics", "traceroute": "cpes.diagnostics",
	"wifi": "cpes.wifi.write", "pppoe": "cpes.pppoe.write", "firmware": "firmware.manage", "factory_reset": "cpes.factory_reset"}

var diagHost = regexp.MustCompile(`^[A-Za-z0-9.:-]{1,253}$`)

// createTask: ações numa CPE (sincronizar, diagnósticos, reiniciar e as de gestão, em manage.go). A tarefa fica na fila e o ACS
// pede à CPE que se conecte agora (Connection Request); sem resposta, ela roda no próximo informe periódico.
func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	id, ok := cpeID(w, r)
	if !ok {
		return
	}
	var in struct {
		Type string `json:"type"`
		Host string `json:"host"`
		manageIn
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	p, known := taskPerm[in.Type]
	if !known {
		fail(w, 400, "bad_request", "Ação desconhecida.")
		return
	}
	u := userOf(r)
	if !u.Can(p) {
		fail(w, 403, "forbidden", "Seu perfil não tem a permissão "+p+".")
		return
	}
	var params any
	if in.Type == "ping" || in.Type == "traceroute" {
		in.Host = strings.TrimSpace(in.Host)
		if in.Host == "" {
			in.Host = "8.8.8.8"
		}
		if !diagHost.MatchString(in.Host) {
			fail(w, 400, "bad_request", "Destino inválido.")
			return
		}
		params = map[string]string{"host": in.Host}
	}
	ctx := r.Context()
	var exists, blocked bool
	must(s.St.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM cpes WHERE id=$1), EXISTS (SELECT 1 FROM cpes c JOIN cpe_blocks b ON b.serial=upper(c.serial_number) WHERE c.id=$1)`, id).Scan(&exists, &blocked))
	if blocked {
		fail(w, 409, "blocked", msgBlocked)
		return
	}
	if !exists {
		fail(w, 404, "not_found", "CPE não encontrada.")
		return
	}
	var secretEnc []byte
	if manageTask[in.Type] {
		var msg string
		if params, secretEnc, msg = s.manageParams(ctx, id, in.Type, in.manageIn); msg != "" {
			fail(w, 400, "bad_request", msg)
			return
		}
	}
	var open int
	must(s.St.DB.QueryRow(ctx, `SELECT count(*) FROM cpe_tasks WHERE cpe_id=$1 AND type=$2 AND status IN ('queued','running')`, id, in.Type).Scan(&open))
	if open > 0 {
		fail(w, 409, "already_queued", "Já existe uma ação igual esperando esta CPE.")
		return
	}
	tid, err := s.St.AddTask(ctx, store.NewTask{CPEID: id, Type: in.Type, By: u.Name, Params: params, Secret: secretEnc})
	if err != nil {
		logErr("createTask", err)
		fail(w, 500, "db", "Não consegui criar a ação.")
		return
	}
	s.audit(r, "cpe.task."+in.Type, &id, params, "success", "")
	resp := s.callCPE(ctx, id)
	resp["id"], resp["status"] = tid, "queued"
	writeJSON(w, http.StatusAccepted, resp)
}

// callCPE chama a CPE agora (Connection Request) e diz em português o que esperar.
func (s *Server) callCPE(ctx context.Context, id string) map[string]any {
	resp := map[string]any{}
	var crURL, crUser string
	var crPass []byte
	if err := s.St.DB.QueryRow(ctx, `SELECT connection_request_url, conn_req_user, conn_req_pass_enc FROM cpes WHERE id=$1`, id).Scan(&crURL, &crUser, &crPass); err != nil {
		logErr("callCPE", err)
		crURL = ""
	}
	if crURL == "" || crUser == "" || len(crPass) == 0 || s.Q == nil {
		resp["connection_request"] = "unavailable"
		resp["message"] = "A ação roda quando a CPE fizer o próximo informe (o ACS ainda não tem as credenciais de Connection Request desta CPE)."
		return resp
	}
	pass, err := s.St.Box.OpenString(crPass)
	if err != nil {
		resp["connection_request"] = "unavailable"
		return resp
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := acs.ConnectionRequest(cctx, crURL, crUser, pass, s.Cfg.Networks()); err != nil {
		log.Printf("api: Connection Request %s: %v", id, err)
		resp["connection_request"] = "failed"
		resp["message"] = "A CPE não atendeu o pedido de conexão agora (" + err.Error() + "). A ação roda no próximo informe."
		if strings.Contains(err.Error(), "recusou as credenciais") {
			_, _ = s.St.DB.Exec(ctx, `UPDATE cpes SET conn_req_state='' WHERE id=$1`, id) // regrava na próxima sessão
		}
	} else {
		resp["connection_request"] = "ok"
		resp["message"] = "A CPE foi chamada e deve se conectar em alguns segundos."
	}
	return resp
}

// linkCPE: vínculo manual com assinante (CPE sem PPPoE, roteiro D28) ou volta ao automático.
func (s *Server) linkCPE(w http.ResponseWriter, r *http.Request) {
	id, ok := cpeID(w, r)
	if !ok {
		return
	}
	var in struct {
		Auto  bool   `json:"auto"`
		Login string `json:"login"` // chave do assinante (login PPPoE ou código)
		Name  string `json:"name"`
		Code  string `json:"code"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	ctx := r.Context()
	if in.Auto {
		mustExec(s.St.DB.Exec(ctx, `UPDATE cpes SET link_source='', subscriber_id=NULL WHERE id=$1`, id))
		s.audit(r, "cpe.link_auto", &id, nil, "success", "")
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	key := strings.ToLower(strings.TrimSpace(in.Login))
	if i := strings.IndexByte(key, '@'); i > 0 {
		key = key[:i]
	}
	if key == "" {
		fail(w, 400, "bad_request", "Informe o login ou código do assinante.")
		return
	}
	var sub int64
	if err := s.St.DB.QueryRow(ctx, `INSERT INTO subscribers(pppoe_base,name,code,source,current_cpe_id) VALUES($1,$2,$3,'manual',$4)
		ON CONFLICT (pppoe_base) DO UPDATE SET name=COALESCE(NULLIF(EXCLUDED.name,''),subscribers.name),
			code=COALESCE(NULLIF(EXCLUDED.code,''),subscribers.code), current_cpe_id=EXCLUDED.current_cpe_id, updated_at=now()
		RETURNING id`, key, strings.TrimSpace(in.Name), strings.TrimSpace(in.Code), id).Scan(&sub); err != nil {
		logErr("linkCPE", err)
		fail(w, 500, "db", "Não consegui vincular.")
		return
	}
	mustExec(s.St.DB.Exec(ctx, `UPDATE cpes SET subscriber_id=$2, link_source='manual' WHERE id=$1`, id, sub))
	s.audit(r, "cpe.link_manual", &id, in, "success", "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "subscriber_id": sub})
}

func (s *Server) deleteCPE(w http.ResponseWriter, r *http.Request) {
	id, ok := cpeID(w, r)
	if !ok {
		return
	}
	var serial string
	if err := s.St.DB.QueryRow(r.Context(), `DELETE FROM cpes WHERE id=$1 RETURNING serial_number`, id).Scan(&serial); err != nil {
		if !isNoRows(err) {
			logErr("deleteCPE", err)
			fail(w, 500, "db", "Não consegui apagar a CPE.")
			return
		}
		fail(w, 404, "not_found", "CPE não encontrada.")
		return
	}
	mustExec(s.St.DB.Exec(r.Context(), `DELETE FROM cpe_metrics WHERE cpe_id=$1`, id))
	s.audit(r, "cpe.delete", nil, map[string]string{"serial_number": serial}, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// fieldSearch: Modo Campo — o técnico acha a CPE pelo serial (etiqueta), login PPPoE ou MAC.
func (s *Server) fieldSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	if len(q) < 4 {
		fail(w, 400, "bad_request", "Digite pelo menos 4 caracteres do serial, login ou MAC.")
		return
	}
	cond, args := searchCPE(q, nil)
	s.jsonRows(w, r, `SELECT c.id, c.serial_number, c.manufacturer, c.product_class, c.pppoe_username, c.status, c.rx_power, c.tx_power,
			c.last_inform_at, c.wifi, sb.name AS subscriber_name
		FROM cpes c LEFT JOIN subscribers sb ON sb.id=c.subscriber_id
		WHERE `+cond+` ORDER BY c.last_inform_at DESC NULLS LAST LIMIT 20`, args...)
}

var _ = store.KeyACSUser

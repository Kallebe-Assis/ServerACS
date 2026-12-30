package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Kallebe-Assis/ServerACS/internal/config"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

const msgBlocked = "Este roteador está bloqueado. Desbloqueie em Recuperação para mexer nele."

type recTask struct {
	Type     string          `json:"type"`
	Status   string          `json:"status"`
	Result   json.RawMessage `json:"result"`
	Code     string          `json:"error_code"`
	Finished *time.Time      `json:"finished_at"`
}

type recItem struct {
	ID       int64      `json:"id"`
	Serial   string     `json:"serial"`
	Man      string     `json:"manufacturer"`
	Class    string     `json:"product_class"`
	Software string     `json:"software_version"`
	IP       string     `json:"ip"`
	OtherIP  *string    `json:"other_ip"`
	First    time.Time  `json:"first_seen_at"`
	Last     time.Time  `json:"last_seen_at"`
	By       string     `json:"released_by"`
	Until    *time.Time `json:"released_until"`
	Note     string     `json:"note"`
	State    string     `json:"state"` // pending | released | sent | done | failed
	Here     bool       `json:"here"`  // chamou nos últimos 5 minutos
	Tasks    []recTask  `json:"tasks"`
	// o que o painel já sabe deste serial
	CPE      *string `json:"cpe_id"`
	Login    string  `json:"pppoe_username"`
	Sub      string  `json:"subscriber_name"`
	Twin     bool    `json:"twin"` // o mesmo serial está informando pela rede normal: pode ser imitação
	Saved    bool    `json:"saved"`
	SSID     string  `json:"ssid"`
	SSID5    string  `json:"ssid5"`
	VLAN     int     `json:"vlan"`
	HasPPPPw bool    `json:"has_pppoe_password"`
	HasWiFi  bool    `json:"has_wifi_password"`
}

func (x *recItem) settle(live bool) {
	open, sent, failed, end := false, false, false, time.Time{}
	for _, t := range x.Tasks {
		switch t.Status {
		case "queued":
			open = true
		case "running":
			sent = sent || t.Type == "pppoe"
		case "failed", "expired":
			failed = failed || t.Type == "pppoe"
		}
		if t.Finished != nil && t.Finished.After(end) {
			end = *t.Finished
		}
	}
	switch {
	case sent:
		x.State = "sent"
	case open && live:
		x.State = "released"
	case len(x.Tasks) == 0 || open || x.Last.After(end):
		x.State = "pending"
	case failed:
		x.State = "failed"
	default:
		x.State = "done"
	}
}

func (s *Server) recoveryItems(ctx context.Context) []*recItem {
	rows, err := s.St.DB.Query(ctx, `SELECT r.id, r.serial, r.manufacturer, r.product_class, r.software_version, host(r.ip),
			CASE WHEN r.other_ip_at > now() - interval '1 hour' THEN host(r.other_ip) END, r.first_seen_at, r.last_seen_at, r.released_by, r.released_until, r.note,
			COALESCE(r.released_until > now(), false), r.last_seen_at > now() - interval '5 minutes',
			(SELECT COALESCE(jsonb_agg(jsonb_build_object('type',t.type,'status',t.status,'result',t.result,'error_code',t.error_code,'finished_at',t.finished_at) ORDER BY t.id), '[]'::jsonb) FROM cpe_tasks t WHERE t.id = ANY(r.tasks)),
			c.id::text, COALESCE(c.pppoe_username,''), COALESCE(sb.name,''), COALESCE(c.last_inform_at > r.first_seen_at + interval '1 minute' AND c.last_inform_at > now() - interval '30 minutes', false), p.config_enc
		FROM recovery_requests r
		LEFT JOIN LATERAL (SELECT * FROM cpes WHERE upper(serial_number)=upper(r.serial) ORDER BY oui=r.oui DESC, last_inform_at DESC NULLS LAST LIMIT 1) c ON true
		LEFT JOIN subscribers sb ON sb.id=c.subscriber_id LEFT JOIN provisions p ON upper(p.serial)=upper(r.serial)
		WHERE NOT EXISTS (SELECT 1 FROM cpe_blocks b WHERE b.serial=upper(r.serial)) ORDER BY r.first_seen_at DESC, r.id DESC LIMIT 500`)
	must(err)
	defer rows.Close()
	out := []*recItem{}
	for rows.Next() {
		x, live := &recItem{}, false
		var tasks, enc []byte
		must(rows.Scan(&x.ID, &x.Serial, &x.Man, &x.Class, &x.Software, &x.IP, &x.OtherIP, &x.First, &x.Last, &x.By, &x.Until, &x.Note, &live, &x.Here, &tasks,
			&x.CPE, &x.Login, &x.Sub, &x.Twin, &enc))
		must(json.Unmarshal(tasks, &x.Tasks))
		var p store.Provision
		if len(enc) > 0 && s.St.Open(enc, &p) == nil {
			x.Saved, x.SSID, x.SSID5, x.VLAN, x.HasPPPPw, x.HasWiFi = true, p.SSID, p.SSID5, p.VLAN, p.PPPPass != "", p.WiFiPass != ""
			if p.PPPoE != "" {
				x.Login = p.PPPoE
			}
		}
		x.settle(live)
		if x.State != "pending" {
			x.Twin = false // já resolvido: voltar pela rede normal é o esperado
		}
		out = append(out, x)
	}
	must(rows.Err())
	return out
}

// listRecovery: GET /recovery — quem espera liberação, o que foi liberado, os bloqueados e a faixa em uso.
func (s *Server) listRecovery(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var blocks json.RawMessage
	must(s.St.DB.QueryRow(ctx, `SELECT COALESCE(jsonb_agg(to_jsonb(x)), '[]'::jsonb) FROM (SELECT b.serial, b.reason, b.created_by, b.created_at, b.hits, host(b.last_ip) AS last_ip, b.last_seen_at,
			(SELECT c.id FROM cpes c WHERE upper(c.serial_number)=b.serial ORDER BY c.last_inform_at DESC NULLS LAST LIMIT 1) AS cpe_id
		FROM cpe_blocks b ORDER BY b.created_at DESC LIMIT 1000) x`).Scan(&blocks))
	nets, err := s.St.Read(ctx, store.KeyRecoveryNetworks)
	must(err)
	writeJSON(w, http.StatusOK, map[string]any{"items": s.recoveryItems(ctx), "blocks": blocks, "network": nets,
		"acs_url": s.St.Get(ctx, store.KeyACSPublicURL, ""), "cwmp_port": strings.TrimPrefix(s.Cfg.CWMPAddr[strings.LastIndex(s.Cfg.CWMPAddr, ":"):], ":")})
}

// pendingRecovery: quantos esperam liberação agora (número no menu).
func (s *Server) pendingRecovery(w http.ResponseWriter, r *http.Request) {
	n := 0
	for _, x := range s.recoveryItems(r.Context()) {
		if x.State == "pending" && x.Here {
			n++
		}
	}
	writeJSON(w, http.StatusOK, map[string]int{"pending": n})
}

// releaseRecovery: autoriza um roteador a receber o PPPoE (e o Wi-Fi), por 30 minutos e só no endereço que a pessoa
// viu na tela.
func (s *Server) releaseRecovery(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IP   string `json:"ip"`
		Keep bool   `json:"keep"`
		store.Provision
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	ctx, p := r.Context(), in.Provision
	id, _ := strconv.ParseInt(chi.URLParam(r, "rid"), 10, 64)
	var serial string
	if err := s.St.DB.QueryRow(ctx, `SELECT serial FROM recovery_requests WHERE id=$1`, id).Scan(&serial); err != nil {
		if !isNoRows(err) {
			must(err)
		}
		fail(w, 404, "not_found", "Este pedido não existe mais.")
		return
	}
	if _, err := netip.ParseAddr(in.IP); err != nil {
		fail(w, 400, "bad_request", "Endereço inválido.")
		return
	}
	pid, old, err := s.St.FindProvision(ctx, serial)
	if err != nil {
		logErr("recuperação", err)
		old = nil // cadastro ilegível: a pessoa digita tudo
	}
	p.PPPoE = strings.TrimSpace(p.PPPoE)
	if old != nil {
		if p.PPPPass == "" && p.PPPoE == old.PPPoE {
			p.PPPPass = old.PPPPass
		}
		if p.SSID != "" && p.WiFiPass == "" {
			p.WiFiPass = old.WiFiPass
		}
		if p.SSID != "" && p.Pass5 == "" {
			p.Pass5 = old.Pass5
		}
	}
	if p.PPPoE == "" {
		fail(w, 400, "bad_request", "Informe o login PPPoE.")
		return
	}
	if msg := checkProvision(serial, p); msg != "" {
		fail(w, 400, "bad_request", msg)
		return
	}
	cpe, err := s.St.ReleaseRecovery(ctx, store.Release{RequestID: id, IP: in.IP, By: userOf(r).Name, Config: p})
	if errors.Is(err, store.ErrMoved) {
		fail(w, 409, "moved", "Este roteador mudou de endereço ou foi bloqueado enquanto você preenchia. Confira na lista e libere de novo.")
		return
	}
	must(err)
	if in.Keep {
		if pid > 0 {
			must(s.St.SaveProvision(ctx, pid, p))
		} else {
			mustExec(s.St.DB.Exec(ctx, `INSERT INTO provisions(serial,config_enc,created_by) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, serial, s.St.Seal(p), userOf(r).Name))
		}
	}
	s.audit(r, "recovery.release", &cpe, map[string]any{"serial_number": serial, "ip": in.IP, "login": p.PPPoE, "ssid": p.SSID}, "success", "")
	writeJSON(w, http.StatusOK, map[string]any{"cpe_id": cpe})
}

func (s *Server) cancelRecovery(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "rid"), 10, 64)
	ok, err := s.St.CancelRelease(r.Context(), id)
	if errors.Is(err, store.ErrMoved) {
		fail(w, 404, "not_found", "Este pedido não existe mais.")
		return
	}
	must(err)
	if !ok {
		fail(w, 409, "too_late", "Tarde demais: o roteador já recebeu a configuração.")
		return
	}
	s.audit(r, "recovery.cancel", nil, map[string]int64{"id": id}, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// addBlock bloqueia um serial em qualquer rede.
func (s *Server) addBlock(w http.ResponseWriter, r *http.Request) {
	var in struct{ Serial, Reason string }
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	in.Serial, in.Reason = strings.TrimSpace(in.Serial), strings.TrimSpace(in.Reason)
	ctx := r.Context()
	if !serialRe.MatchString(in.Serial) {
		var known bool // CPE de serial fora do comum, mas que já está no painel
		must(s.St.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM cpes WHERE upper(serial_number)=upper($1))`, in.Serial).Scan(&known))
		if !known || in.Serial == "" {
			fail(w, 400, "bad_request", "Serial inválido: copie como está na etiqueta (de 4 a 64 letras e números).")
			return
		}
	}
	if len(in.Reason) > 200 {
		fail(w, 400, "bad_request", "O motivo pode ter até 200 caracteres.")
		return
	}
	must(s.St.Block(ctx, in.Serial, in.Reason, userOf(r).Name))
	s.audit(r, "recovery.block", nil, map[string]string{"serial_number": in.Serial, "reason": in.Reason}, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) deleteBlock(w http.ResponseWriter, r *http.Request) {
	serial, err := url.PathUnescape(chi.URLParam(r, "serial"))
	if err != nil {
		serial = chi.URLParam(r, "serial")
	}
	if mustExec(s.St.DB.Exec(r.Context(), `DELETE FROM cpe_blocks WHERE serial=upper($1)`, serial)).RowsAffected() == 0 {
		fail(w, 404, "not_found", "Este serial não está bloqueado.")
		return
	}
	s.audit(r, "recovery.unblock", nil, map[string]string{"serial_number": serial}, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// putRecoveryNetwork liga (faixa) ou desliga (vazio) a rede de recuperação.
func (s *Server) putRecoveryNetwork(w http.ResponseWriter, r *http.Request) {
	var in struct{ Network string }
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	ctx := r.Context()
	nets, err := config.ParsePrefixes(in.Network)
	if err != nil {
		fail(w, 400, "bad_request", "Rede de recuperação: "+err.Error()+".")
		return
	}
	if len(nets) > 0 && s.St.Get(ctx, store.KeyACSPublicURL, "") == "" {
		fail(w, 400, "no_url", "Preencha antes a URL do ACS em Adoção → Ajustes: é o endereço que fica gravado no roteador recuperado.")
		return
	}
	own, _ := net.InterfaceAddrs()
	for _, p := range nets {
		if p.Addr().Is4() && p.Bits() < 20 || p.Addr().Is6() && p.Bits() < 56 {
			fail(w, 400, "bad_request", "A faixa "+p.String()+" é grande demais: use uma só para isto, como um /24.")
			return
		}
		if a, err := netip.ParseAddr(s.clientIP(r)); err == nil && p.Contains(a.Unmap()) {
			fail(w, 400, "lockout", "Seu endereço ("+a.String()+") está nesta faixa, e ela não abre o painel. Use uma faixa separada.")
			return
		}
		for _, o := range own {
			if a, err := netip.ParsePrefix(o.String()); err == nil && !a.Addr().IsLoopback() && p.Contains(a.Addr().Unmap()) {
				fail(w, 400, "bad_request", "O próprio servidor está nesta faixa ("+a.Addr().String()+"). Use uma faixa separada.")
				return
			}
		}
		var n int64
		must(s.St.DB.QueryRow(ctx, `SELECT count(*) FROM cpes WHERE remote_ip <<= $1::cidr AND last_inform_at > now() - interval '24 hours'`, p.String()).Scan(&n))
		if n > 0 {
			fail(w, 409, "in_use", "Há CPEs em uso nesta faixa ("+strconv.FormatInt(n, 10)+" nas últimas 24 horas), e elas deixariam de ser atendidas. Use uma faixa só para a recuperação.")
			return
		}
	}
	v := strings.Join(prefixesString(nets), ", ")
	must(s.St.Set(ctx, store.KeyRecoveryNetworks, v))
	s.St.LoadNetworks(ctx, s.Cfg)
	s.audit(r, "recovery.network", nil, map[string]string{"network": v}, "success", "")
	writeJSON(w, http.StatusOK, map[string]string{"network": v})
}

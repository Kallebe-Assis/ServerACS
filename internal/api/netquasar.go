package api

// Integração com o NetQuasar (roteiro §17). Configuração no painel (settings.manage) e rotas para o NetQuasar
// (/api/v1/integrations/netquasar/…), autenticadas pela assinatura HMAC (nqint), sem sessão.

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/buildinfo"
	"github.com/Kallebe-Assis/ServerACS/internal/nqint"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

func (s *Server) getNetQuasar(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var pending, failing int64
	var lastErr string
	_ = s.St.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE nq_attempts = 0), count(*) FILTER (WHERE nq_attempts > 0),
			COALESCE(max(nq_error) FILTER (WHERE nq_attempts > 0), '')
		FROM alerts WHERE (nq_open_sent_at IS NULL AND opened_at > now() - interval '24 hours')
		   OR (status='closed' AND nq_close_sent_at IS NULL AND nq_open_sent_at IS NOT NULL)`).Scan(&pending, &failing, &lastErr)
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":         nqint.Load(ctx, s.St),
		"panel_public_url": s.St.Get(ctx, store.KeyPanelPublicURL, ""),
		"pending":          pending,
		"failing":          failing,
		"last_error":       lastErr,
		"api_base":         "/api/v1/integrations/netquasar",
	})
}

func validURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "https" || p.Scheme == "http") && p.Host != ""
}

func (s *Server) putNetQuasar(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WebhookURL     string   `json:"webhook_url"`
		PanelURL       string   `json:"panel_url"`
		PanelPublicURL string   `json:"panel_public_url"`
		Events         []string `json:"events"`
		Secret         string   `json:"secret"`     // vazio = mantém
		NewSecret      bool     `json:"new_secret"` // gera um segredo novo (mostrado uma vez)
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	for _, u := range []*string{&in.WebhookURL, &in.PanelURL, &in.PanelPublicURL} {
		*u = strings.TrimSpace(*u)
		if *u != "" && !validURL(*u) {
			fail(w, 400, "bad_request", "Endereço inválido: "+*u+" (use https://…).")
			return
		}
	}
	for _, e := range in.Events {
		if _, ok := ruleLimits[e]; !ok && e != "disk_guard" {
			fail(w, 400, "bad_request", "Tipo de alerta desconhecido: "+e+".")
			return
		}
	}
	ctx := r.Context()
	must(s.St.Set(ctx, store.KeyNQWebhookURL, in.WebhookURL))
	must(s.St.Set(ctx, store.KeyNQPanelURL, strings.TrimRight(in.PanelURL, "/")))
	must(s.St.Set(ctx, store.KeyPanelPublicURL, strings.TrimRight(in.PanelPublicURL, "/")))
	must(s.St.Set(ctx, store.KeyNQEvents, strings.Join(in.Events, ",")))
	shown := ""
	switch {
	case in.NewSecret:
		shown = nqint.NewSecret()
		must(s.St.SetSecret(ctx, store.KeyNQSecret, shown))
	case strings.TrimSpace(in.Secret) != "":
		if len(strings.TrimSpace(in.Secret)) < 16 {
			fail(w, 400, "bad_request", "O segredo precisa de pelo menos 16 caracteres.")
			return
		}
		must(s.St.SetSecret(ctx, store.KeyNQSecret, strings.TrimSpace(in.Secret)))
	}
	if in.WebhookURL != "" && s.St.GetSecret(ctx, store.KeyNQSecret) == "" {
		shown = nqint.NewSecret()
		must(s.St.SetSecret(ctx, store.KeyNQSecret, shown))
	}
	s.audit(r, "settings.netquasar", nil, map[string]any{"webhook_url": in.WebhookURL, "panel_url": in.PanelURL,
		"events": in.Events, "secret_changed": shown != "" || in.Secret != ""}, "success", "")
	out := map[string]any{"settings": nqint.Load(ctx, s.St)}
	if shown != "" {
		out["secret"] = shown // única vez em que o segredo aparece
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) testNetQuasar(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	u := s.St.Get(ctx, store.KeyNQWebhookURL, "")
	sec := s.St.GetSecret(ctx, store.KeyNQSecret)
	if u == "" || sec == "" {
		fail(w, 400, "bad_request", "Configure o endereço do webhook primeiro.")
		return
	}
	d := nqint.Send(ctx, u, sec, "acs.ping", map[string]any{"event": "acs.ping", "sent_at": time.Now().UTC().Format(time.RFC3339),
		"source": map[string]any{"project": "QuasarACS", "version": buildinfo.Version, "panel_url": nqint.PanelURL(ctx, s.St)}})
	writeJSON(w, http.StatusOK, d)
}

// ---- rotas chamadas pelo NetQuasar ----

// nqAuth confere a assinatura e devolve o corpo lido.
func (s *Server) nqAuth(w http.ResponseWriter, r *http.Request, max int64) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(r.Body, max+1))
	if err != nil || int64(len(body)) > max {
		fail(w, http.StatusRequestEntityTooLarge, "too_large", "Corpo grande demais.")
		return nil, false
	}
	if !s.nqLim.allow("nq:"+s.clientIP(r), 600, time.Minute) {
		fail(w, http.StatusTooManyRequests, "rate_limited", "Muitos pedidos; aguarde.")
		return nil, false
	}
	if err := nqint.Verify(s.St.GetSecret(r.Context(), store.KeyNQSecret), r, body, time.Now()); err != nil {
		fail(w, http.StatusUnauthorized, "bad_signature", err.Error())
		return nil, false
	}
	return body, true
}

// nqCPE: GET /api/v1/integrations/netquasar/cpe?pppoe=|serial=|mac=  (até 20 CPEs)
func (s *Server) nqCPE(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.nqAuth(w, r, 0); !ok {
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	cond, arg := "", ""
	switch {
	case q.Get("pppoe") != "":
		cond, arg = `c.pppoe_base = $1`, store.PPPoEBase(q.Get("pppoe"))
	case q.Get("serial") != "":
		cond, arg = `upper(c.serial_number) = upper($1)`, strings.TrimSpace(q.Get("serial"))
	case q.Get("mac") != "":
		cond, arg = `lower(c.mac_wan) = $1`, normMAC(q.Get("mac"))
	default:
		fail(w, 400, "bad_request", "Informe pppoe, serial ou mac.")
		return
	}
	rows, err := s.St.DB.Query(ctx, nqint.CPESelect+` WHERE `+cond+` ORDER BY c.last_inform_at DESC NULLS LAST LIMIT 20`, arg)
	if err != nil {
		logErr("nqCPE", err)
		fail(w, 500, "db", "Erro ao consultar.")
		return
	}
	defer rows.Close()
	panel := nqint.PanelURL(ctx, s.St)
	items := []nqint.CPEInfo{}
	for rows.Next() {
		if c, err := nqint.ScanCPE(rows, panel); err == nil {
			items = append(items, c)
		}
	}
	must(rows.Err())
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func normMAC(m string) string {
	m = strings.ToLower(strings.TrimSpace(m))
	m = strings.NewReplacer("-", ":", ".", "").Replace(m)
	if len(m) == 12 && !strings.Contains(m, ":") {
		var b strings.Builder
		for i := 0; i < 12; i += 2 {
			if i > 0 {
				b.WriteByte(':')
			}
			b.WriteString(m[i : i+2])
		}
		return b.String()
	}
	return m
}

// nqSubscribers: PUT /api/v1/integrations/netquasar/subscribers  {"items":[{"pppoe","name","code"}]} (até 5000)
// Cria ou atualiza o nome/código do assinante pelo login PPPoE. A CPE se liga sozinha pelo PPPoE (vínculo
// manual feito no painel não é trocado).
func (s *Server) nqSubscribers(w http.ResponseWriter, r *http.Request) {
	body, ok := s.nqAuth(w, r, 4<<20)
	if !ok {
		return
	}
	var in struct {
		Items []struct {
			PPPoE string `json:"pppoe"`
			Name  string `json:"name"`
			Code  string `json:"code"`
		} `json:"items"`
	}
	if err := decodeBytes(body, &in); err != nil || len(in.Items) == 0 || len(in.Items) > 5000 {
		fail(w, 400, "bad_request", "Envie {\"items\":[{\"pppoe\",\"name\",\"code\"}]} com 1 a 5000 itens.")
		return
	}
	ctx := r.Context()
	n, skipped := 0, 0
	for _, it := range in.Items {
		base := store.PPPoEBase(it.PPPoE)
		if base == "" {
			skipped++
			continue
		}
		if _, err := s.St.DB.Exec(ctx, `INSERT INTO subscribers(pppoe_base, name, code, source) VALUES($1,$2,$3,'netquasar')
			ON CONFLICT (pppoe_base) DO UPDATE SET name=EXCLUDED.name, code=EXCLUDED.code,
				source=CASE WHEN subscribers.source='manual' THEN 'manual' ELSE 'netquasar' END, updated_at=now()`,
			base, strings.TrimSpace(it.Name), strings.TrimSpace(it.Code)); err != nil {
			skipped++
			continue
		}
		n++
	}
	// CPEs com esse PPPoE ainda sem vínculo
	_, _ = s.St.DB.Exec(ctx, `UPDATE cpes c SET subscriber_id = s.id, link_source='pppoe_auto' FROM subscribers s
		WHERE c.subscriber_id IS NULL AND c.link_source <> 'manual' AND c.pppoe_base <> '' AND c.pppoe_base = s.pppoe_base`)
	s.St.Audit(ctx, "system", "NetQuasar", s.clientIP(r), "subscribers.netquasar_sync", nil, map[string]int{"saved": n, "skipped": skipped}, "success", "")
	writeJSON(w, http.StatusOK, map[string]int{"saved": n, "skipped": skipped})
}

// cpeLookup: GET /api/v1/cpes/lookup?pppoe=|serial=|mac= — usado pelo link /abrir do NetQuasar.
func (s *Server) cpeLookup(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cond, arg := "", ""
	switch {
	case q.Get("pppoe") != "":
		cond, arg = `c.pppoe_base = $1`, store.PPPoEBase(q.Get("pppoe"))
	case q.Get("serial") != "":
		cond, arg = `upper(c.serial_number) = upper($1)`, strings.TrimSpace(q.Get("serial"))
	case q.Get("mac") != "":
		cond, arg = `lower(c.mac_wan) = $1`, normMAC(q.Get("mac"))
	default:
		fail(w, 400, "bad_request", "Informe pppoe, serial ou mac.")
		return
	}
	rows, err := s.St.DB.Query(r.Context(), nqint.CPESelect+` WHERE `+cond+` ORDER BY c.last_inform_at DESC NULLS LAST LIMIT 20`, arg)
	if err != nil {
		logErr("cpeLookup", err)
		fail(w, 500, "db", "Erro ao consultar.")
		return
	}
	defer rows.Close()
	items := []nqint.CPEInfo{}
	for rows.Next() {
		if c, err := nqint.ScanCPE(rows, ""); err == nil {
			items = append(items, c)
		}
	}
	must(rows.Err())
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

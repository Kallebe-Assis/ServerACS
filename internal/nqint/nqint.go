// Package nqint é a integração com o NetQuasar (roteiro §17):
//
//   - Alertas do ACS → NetQuasar por webhook (abertura e fechamento), no mesmo formato do webhook de equipamentos
//     do NetQuasar: cabeçalhos X-NetQuasar-Event, X-NetQuasar-Delivery, X-NetQuasar-Timestamp e
//     X-NetQuasar-Signature = "sha256=" + hex(HMAC-SHA256(segredo, timestamp + "." + corpo)).
//   - NetQuasar → ACS: consulta de CPE por PPPoE/serial/MAC e envio de nomes de assinantes, assinados com o mesmo
//     segredo: X-NetQuasar-Signature = "sha256=" + hex(HMAC-SHA256(segredo, timestamp + "." + MÉTODO + " " +
//     caminho?consulta + "." + corpo)), timestamp com até 5 minutos de diferença.
//
// A queda em massa leva a lista das CPEs afetadas (serial, PPPoE, IP) para o NetQuasar cruzar com OLT/PON do lado
// dele; o nome do assinante vem do NetQuasar (PUT …/subscribers), sem o ACS depender de uma API de lá.
package nqint

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/buildinfo"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

// MaxSkew: diferença máxima de relógio aceita nas consultas assinadas.
const MaxSkew = 5 * time.Minute

// Sign assina um webhook (timestamp + "." + corpo).
func Sign(secret, ts string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts + "."))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// SignRequest assina uma consulta do NetQuasar ao ACS.
func SignRequest(secret, ts, method, uri string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts + "." + strings.ToUpper(method) + " " + uri + "."))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// Verify confere a assinatura de uma consulta recebida.
func Verify(secret string, r *http.Request, body []byte, now time.Time) error {
	if secret == "" {
		return errors.New("integração com o NetQuasar desligada (sem segredo)")
	}
	ts := r.Header.Get("X-NetQuasar-Timestamp")
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return errors.New("X-NetQuasar-Timestamp ausente")
	}
	if d := now.Sub(time.Unix(sec, 0)); d > MaxSkew || d < -MaxSkew {
		return errors.New("relógio fora (mais de 5 minutos de diferença)")
	}
	want := SignRequest(secret, ts, r.Method, r.URL.RequestURI(), body)
	if !hmac.Equal([]byte(want), []byte(r.Header.Get("X-NetQuasar-Signature"))) {
		return errors.New("assinatura inválida")
	}
	return nil
}

// Settings da integração.
type Settings struct {
	WebhookURL string   `json:"webhook_url"`
	PanelURL   string   `json:"panel_url"`
	Events     []string `json:"events"` // tipos de alerta enviados; vazio = todos
	HasSecret  bool     `json:"has_secret"`
}

// Load lê a configuração.
func Load(ctx context.Context, st *store.Store) Settings {
	s := Settings{
		WebhookURL: st.Get(ctx, store.KeyNQWebhookURL, ""),
		PanelURL:   st.Get(ctx, store.KeyNQPanelURL, ""),
		HasSecret:  st.GetSecret(ctx, store.KeyNQSecret) != "",
		Events:     []string{},
	}
	for _, e := range strings.Split(st.Get(ctx, store.KeyNQEvents, ""), ",") {
		if e = strings.TrimSpace(e); e != "" {
			s.Events = append(s.Events, e)
		}
	}
	return s
}

// NewSecret gera um segredo novo.
func NewSecret() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Delivery é o resultado de um envio.
type Delivery struct {
	Status int    `json:"status"`
	Error  string `json:"error,omitempty"`
	MS     int64  `json:"ms"`
}

var client = &http.Client{Timeout: 10 * time.Second}

// Send envia um evento ao webhook do NetQuasar.
func Send(ctx context.Context, url, secret, event string, payload any) Delivery {
	t0 := time.Now()
	body, _ := json.Marshal(payload)
	idb := make([]byte, 12)
	_, _ = rand.Read(idb)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return Delivery{Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "QuasarACS-Webhook/"+buildinfo.Version)
	req.Header.Set("X-NetQuasar-Event", event)
	req.Header.Set("X-NetQuasar-Delivery", hex.EncodeToString(idb))
	req.Header.Set("X-NetQuasar-Timestamp", ts)
	req.Header.Set("X-NetQuasar-Signature", Sign(secret, ts, body))
	res, err := client.Do(req)
	d := Delivery{MS: time.Since(t0).Milliseconds()}
	if err != nil {
		d.Error = err.Error()
		return d
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	d.Status = res.StatusCode
	if res.StatusCode < 200 || res.StatusCode > 299 {
		d.Error = fmt.Sprintf("NetQuasar respondeu %d", res.StatusCode)
	}
	return d
}

// CPEInfo é a CPE como vai para o NetQuasar (webhook e consulta).
type CPEInfo struct {
	ID             string     `json:"id"`
	Serial         string     `json:"serial_number"`
	OUI            string     `json:"oui"`
	Manufacturer   string     `json:"manufacturer"`
	ProductClass   string     `json:"product_class"`
	Software       string     `json:"software_version"`
	MAC            string     `json:"mac_wan"`
	PPPoE          string     `json:"pppoe_username"`
	PPPoEBase      string     `json:"pppoe_base"`
	SubscriberName string     `json:"subscriber_name"`
	SubscriberCode string     `json:"subscriber_code"`
	Status         string     `json:"status"`
	RxPower        *float32   `json:"rx_power"`
	TxPower        *float32   `json:"tx_power"`
	Temperature    *float32   `json:"temperature"`
	RemoteIP       *string    `json:"remote_ip"`
	PPPoEStatus    string     `json:"pppoe_status"`
	LastInformAt   *time.Time `json:"last_inform_at"`
	Link           string     `json:"link,omitempty"` // tela da CPE no painel do ACS
}

// CPESelect: colunas de CPEInfo (sem Link).
const CPESelect = `SELECT c.id::text, c.serial_number, c.oui, c.manufacturer, c.product_class, c.software_version, c.mac_wan,
	c.pppoe_username, c.pppoe_base, COALESCE(s.name,''), COALESCE(s.code,''), c.status, c.rx_power, c.tx_power, c.temperature,
	host(c.remote_ip), c.pppoe_status, c.last_inform_at
	FROM cpes c LEFT JOIN subscribers s ON s.id = c.subscriber_id`

// ScanCPE lê uma linha de CPESelect.
func ScanCPE(row interface{ Scan(...any) error }, panel string) (CPEInfo, error) {
	var c CPEInfo
	err := row.Scan(&c.ID, &c.Serial, &c.OUI, &c.Manufacturer, &c.ProductClass, &c.Software, &c.MAC, &c.PPPoE, &c.PPPoEBase,
		&c.SubscriberName, &c.SubscriberCode, &c.Status, &c.RxPower, &c.TxPower, &c.Temperature, &c.RemoteIP, &c.PPPoEStatus, &c.LastInformAt)
	if err == nil && panel != "" {
		c.Link = strings.TrimRight(panel, "/") + "/cpes/" + c.ID
	}
	return c, err
}

// PanelURL: endereço público do painel do ACS (para os links), se configurado.
func PanelURL(ctx context.Context, st *store.Store) string {
	return strings.TrimRight(st.Get(ctx, store.KeyPanelPublicURL, ""), "/")
}

// Notifier entrega os alertas pendentes (o worker chama a cada minuto).
type Notifier struct {
	St *store.Store
}

const notifyLock = 7547_0004

// Run entrega até 100 eventos pendentes. Falha: tenta de novo com espera crescente (1, 2, 4… até 60 min);
// alertas abertos há mais de 24 h sem entrega são deixados de lado.
func (n *Notifier) Run(ctx context.Context) {
	st := n.St
	url := st.Get(ctx, store.KeyNQWebhookURL, "")
	secret := st.GetSecret(ctx, store.KeyNQSecret)
	if url == "" || secret == "" {
		return
	}
	conn, err := st.DB.Acquire(ctx)
	if err != nil {
		return
	}
	defer conn.Release()
	var got bool
	if conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, notifyLock).Scan(&got) != nil || !got {
		return
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, notifyLock) //nolint:errcheck
	set := Load(ctx, st)
	want := map[string]bool{}
	for _, e := range set.Events {
		want[e] = true
	}
	panel := PanelURL(ctx, st)
	rows, err := st.DB.Query(ctx, `SELECT id, type, scope, COALESCE(cpe_id::text,''), severity, status, title, detail, opened_at, closed_at,
			nq_open_sent_at IS NOT NULL, nq_attempts
		FROM alerts
		WHERE (nq_next_try_at IS NULL OR nq_next_try_at <= now())
		  AND ((nq_open_sent_at IS NULL AND opened_at > now() - interval '24 hours')
		    OR (status = 'closed' AND nq_close_sent_at IS NULL AND nq_open_sent_at IS NOT NULL))
		ORDER BY opened_at LIMIT 100`)
	if err != nil {
		log.Printf("netquasar: %v", err)
		return
	}
	type pend struct {
		id                         int64
		typ, scope, cpeID, sev, st string
		title                      string
		detail                     json.RawMessage
		opened                     time.Time
		closed                     *time.Time
		openSent                   bool
		attempts                   int
	}
	var list []pend
	for rows.Next() {
		var p pend
		if rows.Scan(&p.id, &p.typ, &p.scope, &p.cpeID, &p.sev, &p.st, &p.title, &p.detail, &p.opened, &p.closed, &p.openSent, &p.attempts) == nil {
			list = append(list, p)
		}
	}
	rows.Close()
	for _, p := range list {
		col := "nq_open_sent_at"
		event := "acs.alert.opened"
		if p.openSent {
			col, event = "nq_close_sent_at", "acs.alert.closed"
		}
		if len(want) > 0 && !want[p.typ] {
			// tipo não escolhido: marca como entregue para não ficar na fila
			_, _ = st.DB.Exec(ctx, `UPDATE alerts SET `+col+`=now(), nq_error='' WHERE id=$1`, p.id)
			if !p.openSent && p.st == "closed" {
				_, _ = st.DB.Exec(ctx, `UPDATE alerts SET nq_close_sent_at=now() WHERE id=$1`, p.id)
			}
			continue
		}
		payload := map[string]any{
			"event":   event,
			"sent_at": time.Now().UTC().Format(time.RFC3339),
			"source":  map[string]any{"project": "QuasarACS", "version": buildinfo.Version, "panel_url": panel},
			"alert": map[string]any{"id": p.id, "type": p.typ, "scope": p.scope, "severity": p.sev, "status": p.st,
				"title": p.title, "detail": p.detail, "opened_at": p.opened, "closed_at": p.closed},
		}
		if p.cpeID != "" {
			if c, err := ScanCPE(st.DB.QueryRow(ctx, CPESelect+` WHERE c.id=$1`, p.cpeID), panel); err == nil {
				payload["cpe"] = c
			}
		}
		if p.typ == "mass_offline" {
			payload["cpes"] = affected(ctx, st, p.detail, panel)
		}
		d := Send(ctx, url, secret, event, payload)
		if d.Error == "" {
			_, _ = st.DB.Exec(ctx, `UPDATE alerts SET `+col+`=now(), nq_attempts=0, nq_next_try_at=NULL, nq_error='' WHERE id=$1`, p.id)
			continue
		}
		wait := time.Minute << min(p.attempts, 6)
		_, _ = st.DB.Exec(ctx, `UPDATE alerts SET nq_attempts=nq_attempts+1, nq_next_try_at=now()+$2::interval, nq_error=$3 WHERE id=$1`,
			p.id, fmt.Sprintf("%d seconds", int(wait.Seconds())), d.Error)
		if p.attempts == 0 {
			log.Printf("netquasar: webhook do alerta %d falhou: %s (tenta de novo)", p.id, d.Error)
		}
		break // NetQuasar fora: não insiste nos outros agora
	}
}

// affected devolve as CPEs da queda em massa (até 500), com PPPoE e IP para o NetQuasar achar OLT/PON.
func affected(ctx context.Context, st *store.Store, detail json.RawMessage, panel string) []CPEInfo {
	var d struct {
		WindowMin int `json:"window_min"`
	}
	_ = json.Unmarshal(detail, &d)
	if d.WindowMin <= 0 {
		d.WindowMin = 10
	}
	out := []CPEInfo{}
	rows, err := st.DB.Query(ctx, CPESelect+` WHERE c.status='offline' AND c.id IN (
		SELECT DISTINCT cpe_id FROM cpe_events WHERE type='offline' AND ts > now() - make_interval(mins => $1 + 60))
		ORDER BY c.pppoe_base LIMIT 500`, d.WindowMin)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		if c, err := ScanCPE(rows, panel); err == nil {
			out = append(out, c)
		}
	}
	return out
}

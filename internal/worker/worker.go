// Package worker consome a fila (stream qacs:in) e grava no PostgreSQL: estado das CPEs, eventos, histórico de
// métricas (30 dias), hosts, vínculo com o assinante pelo login PPPoE e o resultado das gravações da v1. Também
// faz a manutenção (partições diárias, limpeza de 30 dias, CPEs que pararam de informar, tarefas vencidas).
package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
	"github.com/Kallebe-Assis/ServerACS/internal/drivers"
	"github.com/Kallebe-Assis/ServerACS/internal/model"
	"github.com/Kallebe-Assis/ServerACS/internal/nqint"
	"github.com/Kallebe-Assis/ServerACS/internal/queue"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

// RetentionDays: prazo padrão (dias) do histórico; o provedor ajusta em Configurações → Retenção (7 a 90).
const RetentionDays = 30

// W é o worker.
type W struct {
	Q       *queue.Q
	St      *store.Store
	Drivers *drivers.Registry
	N       int
	// DiskPath: onde medir o disco para a guarda (padrão "/"); DiskUsage substitui a medida (testes).
	DiskPath  string
	DiskUsage func() (float64, error)

	guard   atomic.Bool // guarda de disco ligada: não grava histórico de métricas
	lastDeg time.Time   // última avaliação da degradação de sinal
}

// Run consome a fila com N goroutines e roda a manutenção até ctx acabar.
func (w *W) Run(ctx context.Context) error {
	if err := w.Q.EnsureGroup(ctx); err != nil {
		return fmt.Errorf("fila: %w", err)
	}
	host, _ := os.Hostname()
	var wg sync.WaitGroup
	n := w.N
	if n < 1 {
		n = 1
	}
	wg.Add(1)
	go func() { defer wg.Done(); w.consume(ctx, host+"-"+strconv.Itoa(os.Getpid()), n) }()
	wg.Add(1)
	go func() { defer wg.Done(); w.maintenance(ctx) }()
	wg.Wait()
	return nil
}

// consume lê a fila num só leitor e distribui as mensagens em n pistas pela CPE (OUI+serial): as mensagens de uma
// mesma sessão (inform → coleta → gravação) são processadas na ordem em que chegaram, e CPEs diferentes em
// paralelo. Sem isso, a gravação das credenciais de uma CPE nova podia rodar antes do inform que cria a CPE e se
// perder (achado no teste de carga com o qacs-sim).
func (w *W) consume(ctx context.Context, consumer string, n int) {
	type job struct {
		m    queue.Msg
		done chan bool // true = pode confirmar (ack)
	}
	lanes := make([]chan job, n)
	var lw sync.WaitGroup
	for i := range lanes {
		lanes[i] = make(chan job, 64)
		lw.Add(1)
		go func(ch chan job) {
			defer lw.Done()
			for j := range ch {
				j.done <- w.process(ctx, j.m)
			}
		}(lanes[i])
	}
	defer func() {
		for _, ch := range lanes {
			close(ch)
		}
		lw.Wait()
	}()
	lastReclaim := time.Time{}
	for ctx.Err() == nil {
		var msgs []queue.Msg
		var err error
		if time.Since(lastReclaim) > time.Minute {
			lastReclaim = time.Now()
			msgs, err = w.Q.Reclaim(ctx, consumer, 2*time.Minute)
		}
		if len(msgs) == 0 && err == nil {
			msgs, err = w.Q.Read(ctx, consumer, int64(50*n), 5*time.Second)
		}
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("worker: fila: %v", err)
				time.Sleep(2 * time.Second)
			}
			continue
		}
		jobs := make([]job, len(msgs))
		for i, m := range msgs {
			jobs[i] = job{m: m, done: make(chan bool, 1)}
			lanes[laneOf(m.Data, n)] <- jobs[i]
		}
		var ack []string
		for _, j := range jobs {
			if <-j.done {
				ack = append(ack, j.m.ID)
			}
		}
		if err := w.Q.Ack(ctx, ack...); err != nil && ctx.Err() == nil {
			log.Printf("worker: ack: %v", err)
		}
	}
}

// laneOf escolhe a pista pela CPE da mensagem.
func laneOf(data []byte, n int) int {
	var k struct {
		Dev cwmp.DeviceID `json:"dev"`
	}
	_ = json.Unmarshal(data, &k)
	h := fnv.New32a()
	h.Write([]byte(k.Dev.OUI + "\x00" + k.Dev.SerialNumber))
	return int(h.Sum32() % uint32(n))
}

// process trata uma mensagem; false = banco fora, a mensagem fica na fila (volta pelo Reclaim).
func (w *W) process(ctx context.Context, m queue.Msg) bool {
	err := w.Handle(ctx, m.Type, m.Data)
	if err == nil {
		return true
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	dbOK := w.St.DB.Ping(pctx) == nil
	cancel()
	if !dbOK {
		log.Printf("worker: banco indisponível, a mensagem fica na fila: %v", err)
		time.Sleep(3 * time.Second)
		return false
	}
	log.Printf("worker: mensagem %s descartada: %v", m.Type, err)
	return true
}

// Handle processa uma mensagem (exportado para os testes).
func (w *W) Handle(ctx context.Context, typ string, data []byte) error {
	switch typ {
	case queue.MsgInform:
		var m model.Inform
		if err := json.Unmarshal(data, &m); err != nil {
			return err
		}
		return w.inform(ctx, &m)
	case queue.MsgCollect:
		var m model.Collect
		if err := json.Unmarshal(data, &m); err != nil {
			return err
		}
		return w.collect(ctx, &m)
	case queue.MsgSettings:
		var m model.Settings
		if err := json.Unmarshal(data, &m); err != nil {
			return err
		}
		return w.settings(ctx, &m)
	}
	return nil
}

func (w *W) driver(slug string, dev cwmp.DeviceID, dm string) *drivers.Driver {
	if d := w.Drivers.Get(slug); d != nil {
		return d
	}
	return w.Drivers.Match(dev, "", dm)
}

func nz(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (w *W) event(ctx context.Context, cpeID, typ string, detail any) {
	var b []byte
	if detail != nil {
		b, _ = json.Marshal(detail)
	}
	_, _ = w.St.DB.Exec(ctx, `INSERT INTO cpe_events(cpe_id,type,detail) VALUES($1,$2,$3)`, cpeID, typ, b)
}

func (w *W) inform(ctx context.Context, m *model.Inform) error {
	d := w.driver(m.Driver, m.Dev, m.DataModel)
	res := d.Extract(m.Params)
	var prevStatus string
	_ = w.St.DB.QueryRow(ctx, `SELECT status FROM cpes WHERE oui=$1 AND serial_number=$2`, m.Dev.OUI, m.Dev.SerialNumber).Scan(&prevStatus)
	bootstrap, boot := false, false
	for _, e := range m.Events {
		switch strings.ToUpper(e) {
		case "0 BOOTSTRAP":
			bootstrap = true
		case "1 BOOT":
			boot = true
		}
	}
	var id string
	err := w.St.DB.QueryRow(ctx, `INSERT INTO cpes (oui, serial_number, manufacturer, product_class, hardware_version, software_version,
			data_model, driver_slug, remote_ip, connection_request_url, last_inform_at, last_events, last_boot_at, status)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::inet,$10,$11,$12, CASE WHEN $13 THEN $11::timestamptz END, 'online')
		ON CONFLICT (oui, serial_number) DO UPDATE SET
			manufacturer = EXCLUDED.manufacturer, product_class = EXCLUDED.product_class,
			hardware_version = COALESCE(NULLIF(EXCLUDED.hardware_version,''), cpes.hardware_version),
			software_version = COALESCE(NULLIF(EXCLUDED.software_version,''), cpes.software_version),
			data_model = EXCLUDED.data_model, driver_slug = EXCLUDED.driver_slug,
			remote_ip = EXCLUDED.remote_ip,
			connection_request_url = COALESCE(NULLIF(EXCLUDED.connection_request_url,''), cpes.connection_request_url),
			last_inform_at = GREATEST(cpes.last_inform_at, EXCLUDED.last_inform_at),
			last_events = EXCLUDED.last_events,
			last_boot_at = COALESCE(EXCLUDED.last_boot_at, cpes.last_boot_at),
			status = CASE WHEN cpes.status = 'offline' THEN 'online' ELSE cpes.status END,
			conn_req_state = CASE WHEN $14 THEN '' ELSE cpes.conn_req_state END,
			interval_state = CASE WHEN $14 THEN '' ELSE cpes.interval_state END,
			updated_at = now()
		RETURNING id::text`,
		m.Dev.OUI, m.Dev.SerialNumber, m.Dev.Manufacturer, m.Dev.ProductClass, res.Str("hardware_version"), res.Str("software_version"),
		m.DataModel, d.Slug, nz(m.RemoteIP), res.Str("conn_req_url"), m.TS, m.Events, boot || bootstrap, bootstrap).Scan(&id)
	if err != nil {
		return fmt.Errorf("gravar CPE %s: %w", m.Dev.SerialNumber, err)
	}
	switch {
	case prevStatus == "":
		w.event(ctx, id, "first_seen", map[string]string{"manufacturer": m.Dev.Manufacturer, "product_class": m.Dev.ProductClass, "ip": m.RemoteIP})
	case prevStatus == "offline":
		w.event(ctx, id, "online", nil)
	}
	if bootstrap && prevStatus != "" {
		w.event(ctx, id, "bootstrap", nil)
	}
	if boot {
		w.event(ctx, id, "boot", nil)
	}
	for _, e := range m.Events {
		if strings.EqualFold(e, "M Reboot") {
			w.event(ctx, id, "reboot_done", nil)
		}
	}
	if bootstrap || prevStatus == "" { // nova ou resetada: aplica o cadastro do serial, se houver
		if _, err := w.St.QueueProvision(ctx, id, m.Dev.SerialNumber, "configuração automática", true); err != nil {
			log.Printf("worker: configuração automática de %s: %v", m.Dev.SerialNumber, err)
		}
	}
	return nil
}

// PPPoEBase: login em minúsculas sem @domínio (chave do assinante).
func PPPoEBase(u string) string { return store.PPPoEBase(u) }

func f32(r *drivers.Result, k string) *float64 {
	if v, ok := r.Float(k); ok {
		return &v
	}
	return nil
}

func i64(r *drivers.Result, k string) *int64 {
	if v, ok := r.Int(k); ok {
		return &v
	}
	return nil
}

func (w *W) collect(ctx context.Context, m *model.Collect) error {
	d := w.driver(m.Driver, m.Dev, m.DataModel)
	res := d.Extract(m.Params)
	crit := w.St.GetFloat(ctx, store.KeySignalCritical, store.DefaultSignalCrit)

	var id, prevStatus, prevPPPoE, linkSource string
	err := w.St.DB.QueryRow(ctx, `INSERT INTO cpes (oui, serial_number, manufacturer, product_class, data_model, driver_slug, last_inform_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (oui, serial_number) DO UPDATE SET updated_at = now()
		RETURNING id::text, status, pppoe_base, link_source`,
		m.Dev.OUI, m.Dev.SerialNumber, m.Dev.Manufacturer, m.Dev.ProductClass, m.DataModel, d.Slug, m.TS).
		Scan(&id, &prevStatus, &prevPPPoE, &linkSource)
	if err != nil {
		return fmt.Errorf("CPE %s: %w", m.Dev.SerialNumber, err)
	}

	rx := f32(res, "rx_power")
	status := "online"
	if rx != nil && *rx < crit {
		status = "critical_signal"
	}
	user := res.Str("pppoe_username")
	base := PPPoEBase(user)
	wifiJSON, _ := json.Marshal(res.WiFi)
	resources := map[string]any{}
	for _, k := range []string{"cpu_pct", "mem_pct", "mem_total", "mem_free"} {
		if v, ok := res.Values[k]; ok {
			resources[k] = v
		}
	}
	resJSON, _ := json.Marshal(resources)
	valJSON, _ := json.Marshal(res.Values)
	var c24, c5 int
	for _, x := range res.WiFi {
		switch x.Band {
		case "5", "6":
			c5 += x.Clients
		default:
			c24 += x.Clients
		}
	}
	active := 0
	for _, h := range res.Hosts {
		if h.Active {
			active++
		}
	}
	_, err = w.St.DB.Exec(ctx, `UPDATE cpes SET
			rx_power=$2, tx_power=$3, temperature=$4, uptime_s=$5, pppoe_uptime_s=$6, pppoe_status=$7,
			pppoe_username = CASE WHEN $8 <> '' THEN $8 ELSE pppoe_username END,
			pppoe_base = CASE WHEN $9 <> '' THEN $9 ELSE pppoe_base END,
			cgnat_ip = COALESCE($10::inet, cgnat_ip), mac_wan = COALESCE(NULLIF($11,''), mac_wan),
			wifi=$12, resources=$13, params=$14,
			inform_interval_s = COALESCE($15, inform_interval_s),
			connection_request_url = COALESCE(NULLIF($16,''), connection_request_url),
			software_version = COALESCE(NULLIF($17,''), software_version),
			status = CASE WHEN status = 'offline' THEN status ELSE $18 END,
			updated_at = now()
		WHERE id=$1`,
		id, rx, f32(res, "tx_power"), f32(res, "temperature"), i64(res, "uptime_s"), i64(res, "pppoe_uptime_s"), res.Str("pppoe_status"),
		user, base, nz(res.Str("wan_ip")), res.Str("mac_wan"), wifiJSON, resJSON, valJSON, i64(res, "inform_interval"),
		res.Str("conn_req_url"), res.Str("software_version"), status)
	if err != nil {
		return fmt.Errorf("atualizar CPE %s: %w", m.Dev.SerialNumber, err)
	}
	if status == "critical_signal" && prevStatus != "critical_signal" {
		w.event(ctx, id, "signal_critical", map[string]any{"rx_power": *rx, "limit": crit})
	} else if status == "online" && prevStatus == "critical_signal" {
		w.event(ctx, id, "signal_normal", map[string]any{"rx_power": rx})
	}
	if base != "" && prevPPPoE != "" && base != prevPPPoE {
		w.event(ctx, id, "pppoe_changed", map[string]string{"from": prevPPPoE, "to": base})
	}
	// vínculo automático pelo login PPPoE (roteiro D28); vínculo manual nunca é trocado sozinho
	if base != "" && linkSource != "manual" {
		var subID int64
		if err := w.St.DB.QueryRow(ctx, `INSERT INTO subscribers(pppoe_base, current_cpe_id) VALUES($1,$2)
			ON CONFLICT (pppoe_base) DO UPDATE SET current_cpe_id=EXCLUDED.current_cpe_id, updated_at=now() RETURNING id`, base, id).Scan(&subID); err == nil {
			_, _ = w.St.DB.Exec(ctx, `UPDATE cpes SET subscriber_id=$2, link_source='pppoe_auto' WHERE id=$1`, id, subID)
		}
	}
	// histórico (todas as leituras, 30 dias); pausado pela guarda de disco (o estado atual continua)
	if !w.guard.Load() {
		w.saveMetric(ctx, id, m, d, res, c24, c5, active)
	}
	// hosts
	if d.Hosts != nil {
		macs := make([]string, 0, len(res.Hosts))
		for _, h := range res.Hosts {
			macs = append(macs, h.MAC)
			_, _ = w.St.DB.Exec(ctx, `INSERT INTO cpe_hosts(cpe_id, mac, hostname, ip, interface, active)
				VALUES ($1,$2,$3,$4,$5,$6)
				ON CONFLICT (cpe_id, mac) DO UPDATE SET hostname=COALESCE(NULLIF(EXCLUDED.hostname,''), cpe_hosts.hostname),
					ip=EXCLUDED.ip, interface=EXCLUDED.interface, active=EXCLUDED.active,
					last_seen_at = CASE WHEN EXCLUDED.active THEN now() ELSE cpe_hosts.last_seen_at END`,
				id, h.MAC, h.Hostname, h.IP, h.Interface, h.Active)
		}
		_, _ = w.St.DB.Exec(ctx, `UPDATE cpe_hosts SET active=false WHERE cpe_id=$1 AND active AND NOT (mac = ANY($2))`, id, macs)
	}
	return nil
}

func (w *W) saveMetric(ctx context.Context, id string, m *model.Collect, d *drivers.Driver, res *drivers.Result, c24, c5, active int) {
	rx := f32(res, "rx_power")
	var pppUp *bool
	if s := res.Str("pppoe_status"); s != "" {
		b := strings.EqualFold(s, "Connected") || strings.EqualFold(s, "Up")
		pppUp = &b
	}
	nHosts := len(res.Hosts)
	_, err := w.St.DB.Exec(ctx, `INSERT INTO cpe_metrics(cpe_id, ts, rx_power, tx_power, temperature, uptime_s, pppoe_up,
			wifi_clients_24, wifi_clients_5, hosts_total, cpu_pct, mem_pct, wan_rx_bytes, wan_tx_bytes)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
		id, m.TS, rx, f32(res, "tx_power"), f32(res, "temperature"), i64(res, "uptime_s"), pppUp,
		nilIfNoWiFi(res, c24), nilIfNoWiFi(res, c5), nilIfNoHosts(d, nHosts, active), f32(res, "cpu_pct"), f32(res, "mem_pct"),
		i64(res, "wan_rx_bytes"), i64(res, "wan_tx_bytes"))
	if err != nil {
		if strings.Contains(err.Error(), "no partition") {
			_, _ = w.St.DB.Exec(ctx, `SELECT qacs_metrics_partitions($1)`, w.St.Retention(ctx, store.KeyRetMetrics))
		}
		log.Printf("worker: métrica de %s não gravada: %v", m.Dev.SerialNumber, err)
	}
}

func nilIfNoWiFi(r *drivers.Result, n int) *int {
	if len(r.WiFi) == 0 {
		return nil
	}
	return &n
}

func nilIfNoHosts(d *drivers.Driver, total, active int) *int {
	if d.Hosts == nil {
		return nil
	}
	_ = total
	return &active
}

func (w *W) settings(ctx context.Context, m *model.Settings) error {
	// a CPE pode ainda não existir se esta mensagem chegou antes do inform (outro processo worker): cria o mínimo
	_, _ = w.St.DB.Exec(ctx, `INSERT INTO cpes(oui, serial_number, manufacturer, product_class) VALUES($1,$2,$3,$4)
		ON CONFLICT (oui, serial_number) DO NOTHING`, m.Dev.OUI, m.Dev.SerialNumber, m.Dev.Manufacturer, m.Dev.ProductClass)
	_, err := w.St.DB.Exec(ctx, `UPDATE cpes SET
			interval_state = COALESCE(NULLIF($3,''), interval_state),
			desired_interval_s = CASE WHEN $4 > 0 THEN $4 ELSE desired_interval_s END,
			inform_interval_s = CASE WHEN $5 > 0 THEN $5 ELSE inform_interval_s END,
			conn_req_state = COALESCE(NULLIF($6,''), conn_req_state),
			conn_req_user = CASE WHEN $6 = 'set' THEN $7 ELSE conn_req_user END,
			conn_req_pass_enc = CASE WHEN $6 = 'set' THEN $8 ELSE conn_req_pass_enc END,
			updated_at = now()
		WHERE oui=$1 AND serial_number=$2`,
		m.Dev.OUI, m.Dev.SerialNumber, m.IntervalState, m.DesiredInterval, m.InformInterval, m.ConnReqState, m.ConnReqUser, m.ConnReqPassEnc)
	if err != nil {
		return err
	}
	var id string
	if w.St.DB.QueryRow(ctx, `SELECT id::text FROM cpes WHERE oui=$1 AND serial_number=$2`, m.Dev.OUI, m.Dev.SerialNumber).Scan(&id) == nil {
		detail := map[string]any{}
		if m.IntervalState != "" {
			detail["inform_interval"] = map[string]any{"state": m.IntervalState, "value": m.DesiredInterval}
		}
		if m.ConnReqState != "" {
			detail["connection_request_credentials"] = m.ConnReqState
		}
		if m.Fault != "" {
			detail["fault"] = m.Fault
		}
		w.event(ctx, id, "acs_write", detail)
		sys := "sistema"
		w.St.Audit(ctx, "system", sys, "", "cpe.acs_write", &id, detail, map[bool]string{true: "error", false: "success"}[m.Fault != ""], m.Fault)
	}
	return nil
}

// ---- manutenção ----

const maintLock = 7547_0002

func (w *W) maintenance(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	lastDaily := time.Time{}
	for {
		w.minutely(ctx)
		if time.Since(lastDaily) > time.Hour {
			lastDaily = time.Now()
			w.Daily(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (w *W) minutely(ctx context.Context) {
	rows, err := w.St.DB.Query(ctx, `UPDATE cpes SET status='offline', updated_at=now()
		WHERE status <> 'offline' AND last_inform_at < now() - make_interval(secs =>
			GREATEST(900, 3 * COALESCE(NULLIF(inform_interval_s,0), NULLIF(desired_interval_s,0), 300)))
		RETURNING id::text`)
	if err == nil {
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		for _, id := range ids {
			w.event(ctx, id, "offline", nil)
		}
	}
	w.DiskGuard(ctx)
	_, _ = w.St.DB.Exec(ctx, `UPDATE cpe_tasks SET status='expired', finished_at=now(), secret_enc=NULL,
		error_code = CASE WHEN status='running' THEN 'no_result' ELSE 'cpe_did_not_connect' END
		WHERE status IN ('queued','running') AND expires_at <= now()`)
	deg := time.Since(w.lastDeg) >= 15*time.Minute
	if deg {
		w.lastDeg = time.Now()
	}
	w.Alerts(ctx, deg)
	(&nqint.Notifier{St: w.St}).Run(ctx) // alertas abertos/fechados → webhook do NetQuasar
}

// Daily cria as partições e apaga o que passou de 30 dias (roda de hora em hora; só um worker por vez).
func (w *W) Daily(ctx context.Context) {
	conn, err := w.St.DB.Acquire(ctx)
	if err != nil {
		return
	}
	defer conn.Release()
	var got bool
	if conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, maintLock).Scan(&got) != nil || !got {
		return
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, maintLock) //nolint:errcheck
	// prazos da tela Configurações → Retenção (7 a 90 dias; padrão 30)
	met, ev, hosts, aud := w.St.Retention(ctx, store.KeyRetMetrics), w.St.Retention(ctx, store.KeyRetEvents),
		w.St.Retention(ctx, store.KeyRetHosts), w.St.Retention(ctx, store.KeyRetAudit)
	steps := []string{
		fmt.Sprintf(`SELECT qacs_metrics_partitions(%d)`, met),
		fmt.Sprintf(`DELETE FROM cpe_events WHERE ts < now() - interval '%d days'`, ev),
		fmt.Sprintf(`DELETE FROM audit_logs WHERE created_at < now() - interval '%d days'`, aud),
		fmt.Sprintf(`DELETE FROM cpe_hosts WHERE last_seen_at < now() - interval '%d days'`, hosts),
		fmt.Sprintf(`DELETE FROM cpe_tasks WHERE created_at < now() - interval '%d days'`, ev),
		fmt.Sprintf(`DELETE FROM alerts WHERE status = 'closed' AND closed_at < now() - interval '%d days'`, ev),
		`DELETE FROM sessions WHERE expires_at < now()`,
		`DELETE FROM recovery_requests WHERE last_seen_at < now() - interval '7 days'`,
	}
	for _, q := range steps {
		if _, err := conn.Exec(ctx, q); err != nil {
			log.Printf("manutenção: %v", err)
		}
	}
}

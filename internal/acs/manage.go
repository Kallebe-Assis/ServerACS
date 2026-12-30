package acs

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
	"github.com/Kallebe-Assis/ServerACS/internal/drivers"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

// Gestão da CPE: Wi-Fi, PPPoE, firmware e padrão de fábrica.
//
// Wi-Fi e PPPoE sempre leem antes de gravar, na mesma sessão (cfg_read → cfg_write), e gravam só o que muda. O PPPoE
// e o firmware não terminam quando a CPE aceita: a ação fica "running" até ela voltar e mostrar o resultado.

const (
	pppoeWait    = "30 minutes"
	firmwareWait = "60 minutes"
)

// waiting é o que a ação "running" guarda para conferir na volta.
type waiting struct {
	Message  string    `json:"message"`
	Username string    `json:"username,omitempty"`
	From     string    `json:"from,omitempty"`
	SentAt   time.Time `json:"sent_at"`
}

func (s *Server) failTask(ctx context.Context, id int64, msg, code string) {
	_ = s.St.SetTask(ctx, id, "failed", map[string]string{"message": msg}, code)
}

func readSteps(names []string, t store.Task) (out []step) {
	for _, n := range names {
		out = append(out, step{Kind: "gpv", Purpose: "cfg_read", Names: []string{n}, TaskID: t.ID, TaskType: t.Type})
	}
	return
}

// manageSteps monta os passos de uma ação de configuração (nil = não é uma, ou já foi resolvida).
func (s *Server) manageSteps(ctx context.Context, se *session, drv *drivers.Driver, t store.Task) []step {
	switch t.Type {
	case "wifi":
		names := drv.WiFiReads()
		if names == nil {
			s.failTask(ctx, t.ID, "o driver desta CPE não conhece o Wi-Fi dela", "unsupported")
			return nil
		}
		return readSteps(names, t)
	case "pppoe":
		return readSteps(drivers.PPPoEReads(se.DataModel), t)
	case "factory_reset":
		return []step{{Kind: "factory_reset", Purpose: "factory_reset", TaskID: t.ID, TaskType: t.Type}}
	case "firmware":
		var p struct {
			ID int64 `json:"firmware_id"`
		}
		_ = jsonUnmarshal(t.Params, &p)
		f, err := s.St.GetFirmware(ctx, p.ID)
		if err != nil {
			return nil // banco fora: tenta no próximo informe
		}
		if f == nil {
			s.failTask(ctx, t.ID, "o arquivo de firmware foi apagado", "firmware_gone")
			return nil
		}
		return []step{{Kind: "download", Purpose: "download", TaskID: t.ID, TaskType: t.Type, URL: s.firmwareURL(se.Base, t.ID, f), File: fileName(f.Name), Size: f.Size}}
	}
	return nil
}

// resumeWaiting confere, na volta da CPE, as ações que ficaram esperando.
func (s *Server) resumeWaiting(ctx context.Context, se *session, tasks []store.Task) {
	for _, t := range tasks {
		var w waiting
		_ = jsonUnmarshal(t.Result, &w)
		switch t.Type {
		case "pppoe":
			se.Steps = append(se.Steps, step{Kind: "gpv", Purpose: "pppoe_check", Names: drivers.PPPoEReads(se.DataModel)[:1], TaskID: t.ID, TaskType: t.Type, Wait: &w})
		case "firmware":
			// há CPE que reinicia com a versão nova sem mandar o TransferComplete
			if se.Software != "" && w.From != "" && se.Software != w.From {
				_ = s.St.SetTask(ctx, t.ID, "done", map[string]string{"message": "Firmware atualizado: de " + w.From + " para " + se.Software + "."}, "")
			}
		}
	}
}

// readDone segue quando a última leitura desta ação terminou.
func (s *Server) readDone(ctx context.Context, se *session, cur *step) {
	if len(se.Steps) == 0 || se.Steps[0].Purpose != "cfg_read" || se.Steps[0].TaskID != cur.TaskID {
		s.planWrite(ctx, se, cur)
	}
}

// planWrite: a CPE respondeu às leituras; calcula o que gravar.
func (s *Server) planWrite(ctx context.Context, se *session, cur *step) {
	params := se.CfgBuf
	se.CfgBuf = nil
	fail := func(err error) { s.failTask(ctx, cur.TaskID, err.Error(), "not_applied") }
	if len(params) == 0 {
		fail(fmt.Errorf("a CPE não deixou ler esta configuração; nada foi gravado"))
		return
	}
	enc, err := s.St.TaskSecret(ctx, cur.TaskID)
	if err != nil {
		return // fica na fila para o próximo informe
	}
	st := step{Kind: "spv", Purpose: "cfg_write", TaskID: cur.TaskID, TaskType: cur.TaskType}
	switch cur.TaskType {
	case "wifi":
		var t store.WiFiTask
		if err = s.St.Open(enc, &t); err == nil {
			drv := s.Drivers.Get(se.Driver)
			if drv == nil {
				return // driver trocado no meio da sessão: tenta no próximo informe
			}
			st.Values, err = drv.WiFiWrite(params, t.Networks, t.Auto)
		}
	case "pppoe":
		var t store.PPPoETask
		if err = s.St.Open(enc, &t); err == nil {
			st.Values, err = drivers.PPPoEWrite(params, t.PPPoEChange, t.Auto)
		}
		// marca antes de mandar: a CPE pode cair assim que aplica, sem responder
		if err == nil && len(st.Values) > 0 {
			err = s.St.WaitTask(ctx, cur.TaskID, pppoeWait, waiting{Message: "A CPE recebeu o login novo. Esperando ela voltar.", Username: t.Username, SentAt: time.Now()})
		}
	}
	if err != nil {
		fail(err)
		return
	}
	if len(st.Values) == 0 {
		_ = s.St.SetTask(ctx, cur.TaskID, "done", map[string]string{"message": "Nada a mudar: a CPE já estava assim."}, "")
		return
	}
	se.Steps = append([]step{st}, se.Steps...)
}

// wrote: a CPE aceitou a gravação.
func (s *Server) wrote(ctx context.Context, se *session, cur *step, status int) {
	if cur.TaskType != "wifi" {
		return // o PPPoE termina no pppoe_check, quando ela voltar
	}
	var t store.WiFiTask
	if enc, err := s.St.TaskSecret(ctx, cur.TaskID); err == nil && s.St.Open(enc, &t) == nil {
		s.keepWiFi(ctx, se, t)
	}
	m := "A CPE gravou a configuração do Wi-Fi."
	if status == 1 {
		m = "A CPE aceitou, mas só aplica depois de reiniciar."
	}
	_ = s.St.SetTask(ctx, cur.TaskID, "done", map[string]string{"message": m}, "")
}

func (s *Server) keepWiFi(ctx context.Context, se *session, t store.WiFiTask) {
	err := s.St.KeepProvision(ctx, se.Dev.SerialNumber, func(p *store.Provision) {
		if p.SSID == "" {
			return
		}
		for _, n := range t.Networks {
			if !n.Main {
				continue
			}
			ssid, pass := &p.SSID, &p.WiFiPass
			if n.Band == "5" {
				if p.SSID5 == "" {
					p.SSID5 = p.SSID
				}
				if p.Pass5 == "" {
					p.Pass5 = p.WiFiPass
				}
				ssid, pass = &p.SSID5, &p.Pass5
			} else if n.Band == "2.4" {
				// a 5 GHz sem nome próprio seguia a 2,4: guarda o que ela tinha antes de mudar esta
				if p.SSID5 == "" {
					p.SSID5 = p.SSID
				}
				if p.Pass5 == "" {
					p.Pass5 = p.WiFiPass
				}
			} else {
				continue
			}
			if n.SSID != nil {
				*ssid = *n.SSID
			}
			if n.Password != nil {
				*pass = *n.Password
			}
		}
	})
	if err != nil {
		log.Printf("cwmp: configuração automática de %s não acompanhou a mudança do Wi-Fi: %v", se.Dev.SerialNumber, err)
	}
}

// pppoeCheck: a CPE voltou depois da troca; confere com que login.
func (s *Server) pppoeCheck(ctx context.Context, se *session, cur *step, params []cwmp.ParameterValue) {
	user, up, secs, err := drivers.PPPoEState(params)
	if err != nil {
		return // a leitura falhou: confere de novo no próximo informe, até vencer
	}
	if user != cur.Wait.Username {
		s.failTask(ctx, cur.TaskID, "A CPE voltou com o login "+user+": ela não aplicou o novo.", "not_applied")
		return
	}
	if !up {
		return // conectando: olha de novo no próximo informe
	}
	m := "A CPE voltou conectada com o login " + user + "."
	if since := time.Since(cur.Wait.SentAt); secs > int(since.Seconds())+30 { // ainda é a conexão de antes da troca
		if since < 10*time.Minute {
			return
		}
		m = "A CPE gravou o login " + user + ", mas continua na conexão antiga. Ele passa a valer quando ela reconectar ou reiniciar."
	}
	var t store.PPPoETask
	if enc, err := s.St.TaskSecret(ctx, cur.TaskID); err == nil && s.St.Open(enc, &t) == nil {
		if err := s.St.KeepProvision(ctx, se.Dev.SerialNumber, func(p *store.Provision) {
			if p.PPPoE == "" {
				return
			}
			p.PPPoE = t.Username
			if t.Password != "" {
				p.PPPPass = t.Password
			}
			if t.VLAN > 0 {
				p.VLAN = t.VLAN
			}
		}); err != nil {
			log.Printf("cwmp: configuração automática de %s não acompanhou o PPPoE novo: %v", se.Dev.SerialNumber, err)
		}
	}
	_ = s.St.SetTask(ctx, cur.TaskID, "done", map[string]string{"message": m}, "")
}

// faultText: o erro da CPE com os parâmetros que ela recusou.
func faultText(f *cwmp.Fault) string {
	m := f.Message
	if len(f.Params) > 0 {
		m += " · " + strings.Join(f.Params, ", ")
	}
	return m
}

// transferDone: a CPE terminou (ou não) de baixar e gravar o firmware.
func (s *Server) transferDone(ctx context.Context, se *session, msg *cwmp.Message) {
	id, err := strconv.ParseInt(strings.TrimPrefix(msg.Key, "qacs-task-"), 10, 64)
	if err != nil || se.CPEID == "" {
		return
	}
	t, err := s.St.RunningTask(ctx, se.CPEID, id)
	if err != nil || t == nil || t.Type != "firmware" {
		return
	}
	if msg.Fault != nil {
		s.failTask(ctx, id, faultText(msg.Fault), msg.Fault.Code)
		return
	}
	var w waiting
	_ = jsonUnmarshal(t.Result, &w)
	m := "Firmware atualizado: de " + w.From + " para " + se.Software + "."
	if se.Software == "" || se.Software == w.From {
		m = "A CPE confirmou a gravação do firmware, mas ainda mostra a versão " + w.From + ". Se continuar assim depois de reiniciar, o arquivo era da mesma versão."
	}
	_ = s.St.SetTask(ctx, id, "done", map[string]string{"message": m}, "")
}

// ---- entrega do firmware ----

func fileName(n string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, path.Base(n))
}

func (s *Server) firmwareToken(task int64) string {
	m := hmac.New(sha256.New, s.nonceSecret)
	fmt.Fprintf(m, "firmware|%d", task)
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// firmwareURL usa o mesmo endereço por onde a CPE chamou o ACS: é o que ela com certeza alcança.
func (s *Server) firmwareURL(base string, task int64, f *store.Firmware) string {
	return fmt.Sprintf("%s/firmware/%d/%s/%s", base, task, s.firmwareToken(task), fileName(f.Name))
}

const firmwareDownloads = 20 // ao mesmo tempo; fora do limite de sessões, para não travar os informes

func (s *Server) serveFirmware(w http.ResponseWriter, r *http.Request, ip string) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/firmware/"), "/")
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || len(parts) != 3 || !hmac.Equal([]byte(parts[1]), []byte(s.firmwareToken(id))) {
		http.NotFound(w, r)
		return
	}
	select {
	case s.fwSlots <- struct{}{}:
		defer func() { <-s.fwSlots }()
	default:
		w.Header().Set("Retry-After", "60")
		http.Error(w, "ocupado", http.StatusServiceUnavailable)
		return
	}
	f, err := s.St.TaskFirmware(r.Context(), id)
	if err != nil {
		http.Error(w, "indisponível", http.StatusServiceUnavailable)
		return
	}
	if f == nil { // ação terminada, vencida ou arquivo apagado: o endereço não vale mais
		http.NotFound(w, r)
		return
	}
	// arquivo grande em link lento passa do prazo normal da porta
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Minute))
	log.Printf("cwmp: %s baixando o firmware %s (%s)", ip, f.Name, r.Method)
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, "", time.Time{}, &store.FirmwareReader{Ctx: r.Context(), St: s.St, ID: f.ID, Size: f.Size})
}

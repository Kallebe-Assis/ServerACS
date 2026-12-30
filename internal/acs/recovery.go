package acs

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
	"github.com/Kallebe-Assis/ServerACS/internal/drivers"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

// Rede de recuperação: o roteador resetado não tem a senha do ACS, então esta faixa entra sem ela. Por isso tudo aqui
// é negado por padrão:
//   - quem não foi liberado só é anotado; o ACS não lê nada dele nem manda configuração;
//   - a liberação vale para um serial, num endereço, por 30 minutos, e só roda as ações dela;
//   - bloqueado, fora do limite ou fora do protocolo: a conexão é derrubada, sem resposta;
//   - na dúvida (banco fora), nada é entregue.

const (
	recoverySlots  = 20 // pedidos ao mesmo tempo, à parte: esta rede não tira vaga das CPEs em serviço
	recoveryPerMin = 90 // pedidos por minuto, por endereço
	recoveryRetry  = 60 // segundos entre uma chamada e outra de quem espera liberação
	blockRefresh   = 2 * time.Second
)

var recoverySerial = regexp.MustCompile(`^[A-Za-z0-9._:-]{4,64}$`)

type rate struct {
	min int64
	n   int
}

// drop derruba a conexão sem responder.
func drop() { panic(http.ErrAbortHandler) }

// isBlocked consulta o banco e conta a tentativa; com ele fora, vale a última lista lida.
func (s *Server) isBlocked(ctx context.Context, serial, ip string) (bool, error) {
	b, err := s.St.Blocked(ctx, serial, ip)
	if err != nil {
		return s.knownBlocked(ctx, serial), err
	}
	if b {
		s.logRefused(ip, "roteador bloqueado ("+serial+")")
	}
	return b, nil
}

// knownBlocked olha a lista em memória (até 2 s de atraso): é o que derruba uma sessão já aberta.
func (s *Server) knownBlocked(ctx context.Context, serial string) bool {
	s.blockMu.Lock()
	defer s.blockMu.Unlock()
	if time.Since(s.blocksAt) > blockRefresh {
		s.blocksAt = time.Now()
		if m, err := s.St.BlockedSerials(ctx); err == nil {
			s.blocks = m
		}
	}
	return s.blocks[strings.ToUpper(serial)]
}

func (s *Server) tooFast(ip string) bool {
	now := time.Now().Unix() / 60
	s.logMu.Lock()
	defer s.logMu.Unlock()
	r := s.rates[ip]
	if r == nil || r.min != now {
		if len(s.rates) > 5000 {
			s.rates = map[string]*rate{}
		}
		r = &rate{min: now}
		s.rates[ip] = r
	}
	r.n++
	return r.n > recoveryPerMin
}

// serveRecovery atende só a rede de recuperação. A senha do ACS, se vier, não muda nada.
func (s *Server) serveRecovery(w http.ResponseWriter, r *http.Request, ip string) {
	if r.Method != http.MethodPost || s.tooFast(ip) {
		drop()
	}
	select {
	case s.recSlots <- struct{}{}:
		defer func() { <-s.recSlots }()
	default:
		drop()
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(20 * time.Second))
	sess := s.findSession(ctx, r, ip)
	if sess != nil && sess.Recovery == 0 {
		sess = nil
	}
	limit := int64(256 << 10)
	if sess != nil {
		limit = maxBody
		if b, err := s.isBlocked(ctx, sess.Dev.SerialNumber, ip); b || err != nil {
			drop()
		}
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || int64(len(body)) > limit {
		drop()
	}
	msg, err := cwmp.Parse(body)
	switch {
	case errors.Is(err, cwmp.ErrEmpty) && sess != nil:
		s.next(ctx, w, sess)
	case err != nil:
		drop()
	case msg.Method == "Inform":
		s.recoveryInform(ctx, w, r, ip, msg)
	case sess != nil && sess.Cur != nil:
		s.handleResponse(ctx, sess, msg)
		s.next(ctx, w, sess)
	default:
		drop()
	}
}

func (s *Server) recoveryInform(ctx context.Context, w http.ResponseWriter, r *http.Request, ip string, msg *cwmp.Message) {
	in := msg.Inform
	d := in.DeviceID
	if !recoverySerial.MatchString(d.SerialNumber) {
		drop()
	}
	blocked, err := s.isBlocked(ctx, d.SerialNumber, ip)
	if blocked {
		drop()
	}
	root := in.Root()
	sw, _ := in.Param(root + "DeviceInfo.SoftwareVersion")
	var rec *store.Recovery
	if err == nil {
		rec, err = s.St.SeeRecovery(ctx, d, strings.TrimSpace(sw), ip)
	}
	if errors.Is(err, store.ErrRecoveryFull) {
		s.logRefused(ip, "pedidos de recuperação demais")
		drop()
	}
	var tasks []store.Task
	if err == nil && rec.Released {
		tasks, err = s.St.RecoveryTasks(ctx, rec.Tasks)
	}
	if err != nil {
		log.Printf("cwmp: recuperação de %s: %v", d.SerialNumber, err)
		w.Header().Set("Retry-After", itoa(recoveryRetry))
		http.Error(w, "indisponível", http.StatusServiceUnavailable)
		return
	}
	dm := cwmp.DataModel(root)
	drv := s.Drivers.Match(d, sw, dm)
	se := &session{ID: newID(), IP: ip, Dev: d, Root: root, DataModel: dm, Driver: drv.Slug, Started: time.Now(), Software: strings.TrimSpace(sw),
		Base: "http://" + r.Host, Recovery: rec.ID}
	for _, t := range tasks {
		switch {
		case t.Type == "wifi" && t.Status == "queued":
			se.Steps = append(se.Steps, s.manageSteps(ctx, se, drv, t)...)
		case t.Type == "pppoe" && t.Status == "queued":
			if st := s.recoveryMgmt(ctx, se); st != nil {
				se.Steps = append([]step{*st}, se.Steps...)
			}
			se.Steps = append(se.Steps, readSteps(drivers.RecoveryReads(dm), t)...)
		case t.Type == "pppoe":
			var wt waiting
			_ = jsonUnmarshal(t.Result, &wt)
			if time.Since(wt.SentAt) > store.RecoveryStale {
				s.failTask(ctx, t.ID, "O roteador recebeu o login, mas continua na rede de recuperação: ele não aplicou.", "not_applied")
			}
		}
	}
	// quem espera chama de novo a cada minuto (de fábrica, muitos só chamariam no dia seguinte)
	if len(tasks) == 0 && s.Q.Once(ctx, "recwait:"+strings.ToUpper(d.SerialNumber)+ip, time.Hour) {
		se.Steps = append(se.Steps, step{Kind: "spv", Purpose: "rec_wait", Values: []cwmp.ParameterValue{
			{Name: root + "ManagementServer.PeriodicInformEnable", Value: "1", Type: "boolean"},
			{Name: root + "ManagementServer.PeriodicInformInterval", Value: itoa(recoveryRetry), Type: "unsignedInt"}}})
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: se.ID, Path: "/", HttpOnly: true})
	s.save(ctx, se)
	writeXML(w, cwmp.InformResponse(msg.ID))
}

// recoveryMgmt grava a senha do ACS: sem ela, o roteador volta à internet mas some do painel.
func (s *Server) recoveryMgmt(ctx context.Context, se *session) *step {
	user, pass := s.St.Get(ctx, store.KeyACSUser, ""), s.St.GetSecret(ctx, store.KeyACSPass)
	if user == "" || pass == "" {
		return nil
	}
	p := se.Root + "ManagementServer."
	return &step{Kind: "spv", Purpose: "rec_mgmt", Values: []cwmp.ParameterValue{{Name: p + "Username", Value: user, Type: "string"}, {Name: p + "Password", Value: pass, Type: "string"}}}
}

// planRecovery: o roteador liberado respondeu às leituras; monta a troca do IP dinâmico pelo PPPoE.
func (s *Server) planRecovery(ctx context.Context, se *session, cur *step, params []cwmp.ParameterValue, t store.PPPoETask) error {
	plan, err := drivers.PlanRecovery(params, t.PPPoEChange)
	if err != nil {
		return err
	}
	st := step{Kind: "spv", Purpose: "cfg_write", TaskID: cur.TaskID, TaskType: cur.TaskType, Values: plan.Values}
	// O endereço definitivo do ACS vai junto com o PPPoE, na mesma gravação: antes, se o PPPoE fosse recusado, o
	// roteador sairia procurando um endereço que esta rede não alcança.
	if u := s.St.Get(ctx, store.KeyACSPublicURL, ""); u != "" {
		st.Alts = append(st.Alts, plan.Values)
		st.Values = append(append([]cwmp.ParameterValue{}, plan.Values...), cwmp.ParameterValue{Name: se.Root + "ManagementServer.URL", Value: u, Type: "string"})
	}
	if plan.Alt != nil {
		st.Alts = append(st.Alts, plan.Alt)
	}
	if plan.Add != "" {
		st.Kind, st.Purpose, st.Object = "add", "rec_add", plan.Add
	} else if err := s.waitLogin(ctx, cur.TaskID, t.Username); err != nil {
		return err
	}
	se.Steps = append([]step{st}, se.Steps...)
	return nil
}

// waitLogin marca antes de mandar: a CPE pode cair assim que aplica, sem responder.
func (s *Server) waitLogin(ctx context.Context, task int64, user string) error {
	return s.St.WaitTask(ctx, task, pppoeWait, waiting{Message: "A CPE recebeu o login novo. Esperando ela voltar.", Username: user, SentAt: time.Now()})
}

// recoveryAdded: a conexão foi criada; grava o login nela.
func (s *Server) recoveryAdded(ctx context.Context, se *session, cur *step, n string) {
	if !digits.MatchString(n) {
		s.failTask(ctx, cur.TaskID, "o roteador criou a conexão PPPoE, mas não disse o número dela", "not_applied")
		return
	}
	var t store.PPPoETask
	enc, err := s.St.TaskSecret(ctx, cur.TaskID)
	if err == nil {
		err = s.St.Open(enc, &t)
	}
	if err == nil {
		err = s.waitLogin(ctx, cur.TaskID, t.Username)
	}
	obj := cur.Object + n + "."
	if err != nil { // cancelada ou banco fora: desfaz
		se.Steps = append([]step{{Kind: "del", Purpose: "rec_del", Object: obj}}, se.Steps...)
		return
	}
	var alts [][]cwmp.ParameterValue
	for _, a := range cur.Alts {
		alts = append(alts, drivers.Fill(a, n))
	}
	se.Steps = append([]step{{Kind: "spv", Purpose: "cfg_write", TaskID: cur.TaskID, TaskType: cur.TaskType, Object: obj,
		Values: drivers.Fill(cur.Values, n), Alts: alts}}, se.Steps...)
}

// mayDeliver confere, antes de cada passo, se a liberação continua valendo: cancelar vale na hora, mesmo com a sessão aberta.
func (s *Server) mayDeliver(ctx context.Context, se *session) bool {
	if p := se.Steps[0].Purpose; p == "rec_wait" || p == "rec_del" {
		return true
	}
	ok, err := s.St.StillReleased(ctx, se.Recovery, se.IP)
	return ok && err == nil
}

var digits = regexp.MustCompile(`^\d{1,9}$`)

// retryAlt: a CPE recusou a gravação; tenta a seguinte, mais simples.
func retryAlt(se *session, cur *step) bool {
	if len(cur.Alts) == 0 {
		return false
	}
	st := *cur
	st.Values, st.Alts = cur.Alts[0], cur.Alts[1:]
	se.Steps = append([]step{st}, se.Steps...)
	return true
}

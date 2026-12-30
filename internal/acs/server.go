// Package acs é a porta CWMP (7547): recebe os Informs, conduz a sessão (coleta, gravações da v1, ações pedidas
// no painel) e publica o que recebeu na fila. Não grava métricas no banco (isso é do worker), então aguenta picos
// (todas as CPEs voltando juntas depois de uma queda de energia) sem travar o PostgreSQL.
//
// Continua respondendo mesmo com a licença bloqueada (roteiro D13).
package acs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash/fnv"
	"io"
	"log"
	mrand "math/rand/v2"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/config"
	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
	"github.com/Kallebe-Assis/ServerACS/internal/drivers"
	"github.com/Kallebe-Assis/ServerACS/internal/model"
	"github.com/Kallebe-Assis/ServerACS/internal/queue"
	"github.com/Kallebe-Assis/ServerACS/internal/secret"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

const (
	cookieName  = "QACS_SID"
	maxBody     = 4 << 20
	maxParams   = 20000
	collectGap  = 60 * time.Second // não coleta de novo se coletou há menos que isto (eventos VALUE CHANGE em rajada)
	authRefresh = 30 * time.Second
)

// Server é a porta CWMP.
type Server struct {
	Cfg     *config.Config
	Q       *queue.Q
	St      *store.Store
	Drivers *drivers.Registry

	nonceSecret []byte
	authMu      sync.Mutex
	auth        *cwmp.Auth
	authAt      time.Time
	logMu       sync.Mutex
	lastRefused map[string]time.Time
	lastNoted   map[string]time.Time // última recusa mostrada na Adoção, por IP e motivo
	noCreds     map[string]int       // pedidos seguidos sem credencial, por IP

	rates    map[string]*rate // pedidos por minuto na rede de recuperação
	recSlots chan struct{}
	blockMu  sync.Mutex
	blocks   map[string]bool // seriais bloqueados
	blocksAt time.Time

	// slots limita os pedidos simultâneos (QACS_CWMP_MAX_SESSIONS); acima disso a CPE recebe 503 + Retry-After
	// e tenta de novo mais tarde (queda de energia num bairro = milhares de "1 BOOT" juntos).
	slots       chan struct{}
	fwSlots     chan struct{} // downloads de firmware ao mesmo tempo
	Busy503     atomic.Int64
	lastBusyLog atomic.Int64
}

// New cria a porta CWMP.
func New(cfg *config.Config, q *queue.Q, st *store.Store, reg *drivers.Registry) *Server {
	h := sha256.Sum256([]byte("qacs-nonce\x00" + cfg.DataKey))
	n := cfg.MaxSessions
	if n <= 0 {
		n = config.DefaultMaxSessions(cfg.Tier)
	}
	return &Server{Cfg: cfg, Q: q, St: st, Drivers: reg, nonceSecret: h[:], lastRefused: map[string]time.Time{},
		lastNoted: map[string]time.Time{}, noCreds: map[string]int{}, slots: make(chan struct{}, n),
		fwSlots: make(chan struct{}, firmwareDownloads), recSlots: make(chan struct{}, recoverySlots), rates: map[string]*rate{}}
}

func (s *Server) getAuth(ctx context.Context) *cwmp.Auth {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if s.auth != nil && time.Since(s.authAt) < authRefresh {
		return s.auth
	}
	a := &cwmp.Auth{
		User:       s.St.Get(ctx, store.KeyACSUser, ""),
		Pass:       s.St.GetSecret(ctx, store.KeyACSPass),
		AllowBasic: s.St.Get(ctx, store.KeyAllowBasic, "0") == "1",
		Secret:     s.nonceSecret,
	}
	if a.User == "" || a.Pass == "" {
		a.User, a.Pass = "", "" // credencial incompleta = sem autenticação (antes do assistente)
	}
	s.auth, s.authAt = a, time.Now()
	return a
}

// InvalidateAuth força reler as credenciais (o painel chama ao trocar).
func (s *Server) InvalidateAuth() {
	s.authMu.Lock()
	s.auth = nil
	s.authMu.Unlock()
}

func remoteAddr(r *http.Request) (netip.Addr, string) {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		a, _ := netip.ParseAddr(r.RemoteAddr)
		return a.Unmap(), a.Unmap().String()
	}
	a := ap.Addr().Unmap()
	return a, a.String()
}

func (s *Server) allowed(a netip.Addr) bool {
	if a.IsLoopback() {
		return true
	}
	for _, p := range s.Cfg.Networks() {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func (s *Server) logRefused(ip, why string) {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	if t, ok := s.lastRefused[ip]; ok && time.Since(t) < 10*time.Minute {
		return
	}
	if len(s.lastRefused) > 5000 {
		s.lastRefused = map[string]time.Time{}
	}
	s.lastRefused[ip] = time.Now()
	log.Printf("cwmp: recusado %s: %s", ip, why)
}

// noteRefused guarda a recusa para a tela de Adoção (no máximo uma gravação a cada 10 s por IP e motivo).
func (s *Server) noteRefused(ctx context.Context, ip, why string) {
	k := ip + "|" + why
	s.logMu.Lock()
	if t, ok := s.lastNoted[k]; ok && time.Since(t) < 10*time.Second {
		s.logMu.Unlock()
		return
	}
	if len(s.lastNoted) > 5000 {
		s.lastNoted = map[string]time.Time{}
	}
	s.lastNoted[k] = time.Now()
	s.logMu.Unlock()
	s.Q.NoteRefused(ctx, ip, why)
}

// authRefused: o primeiro pedido de toda sessão vem sem credencial (é o desafio do Digest); só vira recusa quando a
// CPE insiste sem mandar.
func (s *Server) authRefused(ctx context.Context, r *http.Request, a *cwmp.Auth, ip string) {
	why, noCreds := a.Why(r)
	if noCreds {
		s.logMu.Lock()
		if len(s.noCreds) > 5000 {
			s.noCreds = map[string]int{}
		}
		s.noCreds[ip]++
		n := s.noCreds[ip]
		s.logMu.Unlock()
		if n < 3 {
			return
		}
	}
	if why != "" {
		s.noteRefused(ctx, ip, why)
	}
}

// Handler devolve o http.Handler da porta CWMP.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(s.serve)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	addr, ip := remoteAddr(r)
	if s.Cfg.InRecovery(addr) { // antes de tudo: desta rede não se chega a mais nada
		s.serveRecovery(w, r, ip)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/firmware/") && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		if !s.allowed(addr) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		s.serveFirmware(w, r, ip)
		return
	}
	if r.Method != http.MethodPost {
		if r.Method == http.MethodGet && r.URL.Path == "/health" && addr.IsLoopback() {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
			return
		}
		w.Header().Set("Allow", "POST")
		http.Error(w, "use POST", http.StatusMethodNotAllowed)
		return
	}
	if !s.allowed(addr) {
		s.logRefused(ip, "fora das redes de CPE (QACS_CPE_NETWORKS)")
		s.noteRefused(r.Context(), ip, "endereço fora das redes das CPEs (Configurações → Rede)")
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !s.acquire(r) {
		s.busy(w, ip)
		return
	}
	defer func() { <-s.slots }()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		http.Error(w, "corpo grande demais", http.StatusRequestEntityTooLarge)
		return
	}

	sess := s.findSession(ctx, r, ip)
	if sess == nil {
		a := s.getAuth(ctx)
		if !a.Check(r) {
			s.authRefused(ctx, r, a, ip)
			a.Challenge(w)
			return
		}
		s.logMu.Lock()
		delete(s.noCreds, ip)
		s.logMu.Unlock()
	} else if sess.Recovery != 0 || s.knownBlocked(ctx, sess.Dev.SerialNumber) {
		drop()
	}

	msg, perr := cwmp.Parse(body)
	switch {
	case errors.Is(perr, cwmp.ErrEmpty):
		if sess == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		s.next(ctx, w, sess)
		return
	case perr != nil:
		log.Printf("cwmp: %s mandou XML inválido: %v", ip, perr)
		s.noteRefused(ctx, ip, "a mensagem da CPE não é um XML válido")
		http.Error(w, "XML inválido", http.StatusBadRequest)
		return
	}

	switch msg.Method {
	case "Inform":
		s.handleInform(ctx, w, r, ip, msg)
	case "TransferComplete", "AutonomousTransferComplete":
		if sess != nil && msg.Method == "TransferComplete" {
			s.transferDone(ctx, sess, msg)
		}
		writeXML(w, cwmp.SimpleResponse(msg.ID, msg.Method+"Response"))
	case "GetRPCMethods":
		writeXML(w, cwmp.GetRPCMethodsResponse(msg.ID))
	default:
		if sess == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		s.handleResponse(ctx, sess, msg)
		s.next(ctx, w, sess)
	}
}

func writeXML(w http.ResponseWriter, b []byte) {
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	w.Header().Set("SOAPAction", "")
	_, _ = w.Write(b)
}

// ---- sessão ----

type step struct {
	Kind     string                  `json:"k"`             // gpv | spv | add | del | reboot | factory_reset | download
	Purpose  string                  `json:"p"`             // collect | collect_part | settings | settings_part | diag_start | diag_result | reboot | cfg_read | cfg_write | pppoe_check | factory_reset | download
	Names    []string                `json:"n,omitempty"`   // gpv
	Values   []cwmp.ParameterValue   `json:"v,omitempty"`   // spv
	Alts     [][]cwmp.ParameterValue `json:"alt,omitempty"` // o que tentar se a CPE recusar Values, em ordem
	Object   string                  `json:"o,omitempty"`   // add: onde criar; spv: o que foi criado para ele; del
	TaskID   int64                   `json:"tid,omitempty"`
	TaskType string                  `json:"tt,omitempty"`
	Prefix   string                  `json:"pre,omitempty"`
	URL      string                  `json:"url,omitempty"` // download
	File     string                  `json:"f,omitempty"`
	Size     int64                   `json:"sz,omitempty"`
	Wait     *waiting                `json:"w,omitempty"` // pppoe_check
	// gravações da v1 pendentes (credenciais Connection Request cifradas e intervalo)
	CRUser   string `json:"cru,omitempty"`
	CRPass   []byte `json:"crp,omitempty"`
	Interval int    `json:"iv,omitempty"`
}

type session struct {
	ID              string                `json:"id"`
	IP              string                `json:"ip"`
	Dev             cwmp.DeviceID         `json:"dev"`
	Root            string                `json:"root"`
	DataModel       string                `json:"dm"`
	Driver          string                `json:"drv"`
	CPEID           string                `json:"cpe"`
	ConnReqState    string                `json:"crs"`
	IntervalState   string                `json:"ivs"`
	DesiredInterval int                   `json:"div"`
	Steps           []step                `json:"steps"`
	Cur             *step                 `json:"cur,omitempty"`
	CollectBuf      []cwmp.ParameterValue `json:"buf,omitempty"`
	CfgBuf          []cwmp.ParameterValue `json:"cfg,omitempty"` // leituras de antes de gravar
	Software        string                `json:"sw,omitempty"`
	Base            string                `json:"base,omitempty"` // endereço por onde a CPE chamou (http://host:porta)
	SyncTasks       []int64               `json:"sync,omitempty"`
	Recovery        int64                 `json:"rec,omitempty"` // pedido da rede de recuperação (0 = rede normal)
	MsgID           int                   `json:"mid"`
	Started         time.Time             `json:"t"`
}

func ipKey(ip string) string { return "ipsess:" + ip }

func (s *Server) findSession(ctx context.Context, r *http.Request, ip string) *session {
	var id string
	if c, err := r.Cookie(cookieName); err == nil {
		id = c.Value
	} else if v, err := s.Q.R.Get(ctx, "qacs:"+ipKey(ip)).Result(); err == nil {
		id = v // CPE que não guarda cookie: a sessão é achada pelo IP (único por CPE na rede do provedor)
	}
	if id == "" || len(id) > 64 {
		return nil
	}
	var se session
	if ok, err := s.Q.LoadSession(ctx, id, &se); err != nil || !ok || se.IP != ip {
		return nil
	}
	return &se
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) save(ctx context.Context, se *session) {
	if err := s.Q.SaveSession(ctx, se.ID, se); err != nil {
		log.Printf("cwmp: não consegui gravar a sessão no Redis: %v", err)
	}
	s.Q.R.Set(ctx, "qacs:"+ipKey(se.IP), se.ID, queue.SessionTTL)
}

func (s *Server) end(ctx context.Context, w http.ResponseWriter, se *session) {
	s.Q.EndSession(ctx, se.ID)
	s.Q.R.Del(ctx, "qacs:"+ipKey(se.IP))
	w.WriteHeader(http.StatusNoContent)
}

// jitter: ±7% fixo por CPE (pelo serial), para as CPEs não informarem todas no mesmo segundo (roteiro D30).
func jitter(base int, serial string) int {
	h := fnv.New32a()
	h.Write([]byte(serial))
	pct := int(h.Sum32()%1401) - 700 // -700..700 = -7,00%..+7,00%
	v := base + base*pct/10000
	if v < 60 {
		v = 60
	}
	return v
}

func (s *Server) handleInform(ctx context.Context, w http.ResponseWriter, r *http.Request, ip string, msg *cwmp.Message) {
	in := msg.Inform
	if in.DeviceID.SerialNumber == "" {
		http.Error(w, "Inform sem SerialNumber", http.StatusBadRequest)
		return
	}
	if b, _ := s.isBlocked(ctx, in.DeviceID.SerialNumber, ip); b {
		drop()
	}
	if len(in.Params) > maxParams {
		in.Params = in.Params[:maxParams]
	}
	root := in.Root()
	dm := cwmp.DataModel(root)
	sw, _ := in.Param(root + "DeviceInfo.SoftwareVersion")
	plan, known, err := s.St.Plan(ctx, in.DeviceID.OUI, in.DeviceID.SerialNumber)
	if err != nil {
		log.Printf("cwmp: banco indisponível ao planejar a sessão de %s: %v (respondendo só o Inform)", in.DeviceID.SerialNumber, err)
	}
	drv := s.Drivers.Match(in.DeviceID, sw, dm)
	if plan.DriverSlug != "" {
		if d := s.Drivers.Get(plan.DriverSlug); d != nil && plan.DriverSlug != drv.Slug && d.Source == "upload" {
			drv = d // driver escolhido à mão na tela da CPE
		}
	}
	se := &session{ID: newID(), IP: ip, Dev: in.DeviceID, Root: root, DataModel: dm, Driver: drv.Slug, CPEID: plan.ID,
		ConnReqState: plan.ConnReqState, IntervalState: plan.IntervalState, DesiredInterval: plan.DesiredInterval, Started: time.Now(),
		Software: strings.TrimSpace(sw), Base: "http://" + r.Host}
	if r.TLS != nil {
		se.Base = "https://" + r.Host
	}
	if u := s.St.Get(ctx, store.KeyACSPublicURL, ""); r.Host == "" && u != "" {
		se.Base = strings.TrimSuffix(u, "/")
	}
	if in.HasEvent("0 BOOTSTRAP") {
		// CPE resetada (ou trocou de ACS): o que o ACS gravou nela se perdeu, grava de novo
		se.ConnReqState, se.IntervalState = "", ""
	}
	if se.DesiredInterval <= 0 {
		base := s.St.GetInt(ctx, store.KeyInformInterval, store.DefaultInterval(s.Cfg.Tier))
		se.DesiredInterval = jitter(base, in.DeviceID.SerialNumber)
	}

	_ = s.Q.Publish(ctx, queue.MsgInform, model.Inform{Dev: in.DeviceID, Events: in.Events, Params: in.Params, RemoteIP: ip,
		TS: time.Now().UTC(), DataModel: dm, Driver: drv.Slug})
	s.Q.CountInform(ctx)

	// 1) resultado de diagnóstico que terminou
	var tasks []store.Task
	changed := false
	if known && err == nil {
		if in.HasEvent("8 DIAGNOSTICS COMPLETE") {
			if t, _ := s.St.RunningDiagnostic(ctx, plan.ID); t != nil {
				if pre := drv.Diagnostics[t.Type]; pre != "" {
					se.Steps = append(se.Steps, step{Kind: "gpv", Purpose: "diag_result", Names: []string{pre}, TaskID: t.ID, TaskType: t.Type, Prefix: pre})
				}
			}
		}
		if ws, err := s.St.WaitingTasks(ctx, plan.ID); err == nil && len(ws) > 0 {
			changed = true
			s.resumeWaiting(ctx, se, ws)
		}
		tasks, _ = s.St.OpenTasks(ctx, plan.ID)
	}
	// 2) configurações pedidas (antes da coleta, para ela já mostrar o resultado) e a coleta
	for _, t := range tasks {
		if t.Type == "wifi" || t.Type == "pppoe" {
			xs := s.manageSteps(ctx, se, drv, t)
			se.Steps = append(se.Steps, xs...)
			changed = changed || len(xs) > 0
		}
	}
	force := in.HasEvent("0 BOOTSTRAP") || in.HasEvent("1 BOOT") || in.HasEvent("6 CONNECTION REQUEST") || !known || changed
	for _, t := range tasks {
		if t.Type == "sync" {
			force = true
			se.SyncTasks = append(se.SyncTasks, t.ID)
		}
	}
	key := "collect:" + in.DeviceID.OUI + "-" + in.DeviceID.SerialNumber
	if force {
		s.Q.Forget(ctx, key)
	}
	if s.Q.Once(ctx, key, collectGap) {
		se.Steps = append(se.Steps, step{Kind: "gpv", Purpose: "collect", Names: drv.Collect})
	}
	// 3) ações pedidas no painel (as gravações da v1 entram depois da coleta, quando já sabemos o valor atual)
	for _, t := range tasks {
		switch t.Type {
		case "ping", "traceroute":
			if st := diagStart(drv, t); st != nil {
				se.Steps = append(se.Steps, *st)
			} else {
				_ = s.St.SetTask(ctx, t.ID, "failed", map[string]string{"message": "o driver desta CPE não tem diagnóstico de " + t.Type}, "unsupported")
			}
		case "reboot":
			se.Steps = append(se.Steps, step{Kind: "reboot", Purpose: "reboot", TaskID: t.ID, TaskType: t.Type})
		case "firmware", "factory_reset":
			se.Steps = append(se.Steps, s.manageSteps(ctx, se, drv, t)...)
		}
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: se.ID, Path: "/", HttpOnly: true})
	s.save(ctx, se)
	writeXML(w, cwmp.InformResponse(msg.ID))
}

var hostRe = regexp.MustCompile(`^[A-Za-z0-9.:-]{1,253}$`)

func diagStart(d *drivers.Driver, t store.Task) *step {
	pre := d.Diagnostics[t.Type]
	if pre == "" {
		return nil
	}
	var p struct {
		Host string `json:"host"`
	}
	_ = jsonUnmarshal(t.Params, &p)
	if !hostRe.MatchString(p.Host) {
		return nil
	}
	vals := []cwmp.ParameterValue{{Name: pre + "Host", Value: p.Host}}
	if t.Type == "ping" {
		vals = append(vals,
			cwmp.ParameterValue{Name: pre + "NumberOfRepetitions", Value: "4", Type: "unsignedInt"},
			cwmp.ParameterValue{Name: pre + "Timeout", Value: "3000", Type: "unsignedInt"})
	} else {
		vals = append(vals,
			cwmp.ParameterValue{Name: pre + "NumberOfTries", Value: "1", Type: "unsignedInt"},
			cwmp.ParameterValue{Name: pre + "Timeout", Value: "5000", Type: "unsignedInt"},
			cwmp.ParameterValue{Name: pre + "MaxHopCount", Value: "30", Type: "unsignedInt"})
	}
	vals = append(vals, cwmp.ParameterValue{Name: pre + "DiagnosticsState", Value: "Requested"})
	return &step{Kind: "spv", Purpose: "diag_start", Values: vals, TaskID: t.ID, TaskType: t.Type, Prefix: pre}
}

// next manda o próximo RPC da sessão, ou encerra (204).
func (s *Server) next(ctx context.Context, w http.ResponseWriter, se *session) {
	if len(se.Steps) == 0 {
		s.end(ctx, w, se)
		return
	}
	if se.Recovery != 0 && !s.mayDeliver(ctx, se) {
		s.end(ctx, w, se)
		return
	}
	st := se.Steps[0]
	se.Steps = se.Steps[1:]
	se.Cur = &st
	se.MsgID++
	id := se.ID[:8] + "-" + itoa(se.MsgID)
	var b []byte
	switch st.Kind {
	case "gpv":
		b = cwmp.GetParameterValues(id, st.Names)
	case "spv":
		b = cwmp.SetParameterValues(id, st.Values, "qacs-"+itoa(se.MsgID))
	case "add":
		b = cwmp.AddObject(id, st.Object, "qacs-"+itoa(se.MsgID))
	case "del":
		b = cwmp.DeleteObject(id, st.Object, "qacs-"+itoa(se.MsgID))
	case "reboot":
		b = cwmp.Reboot(id, "qacs-task-"+itoa(int(st.TaskID)))
	case "factory_reset":
		b = cwmp.FactoryReset(id)
	case "download":
		// marca antes de mandar: a CPE pode começar a baixar antes de responder
		_ = s.St.WaitTask(ctx, st.TaskID, firmwareWait, waiting{Message: "A CPE recebeu o pedido e está baixando e gravando o firmware.", From: se.Software, SentAt: time.Now()})
		b = cwmp.Download(id, "qacs-task-"+itoa(int(st.TaskID)), st.URL, st.File, st.Size)
	}
	s.save(ctx, se)
	writeXML(w, b)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func (s *Server) handleResponse(ctx context.Context, se *session, msg *cwmp.Message) {
	cur := se.Cur
	se.Cur = nil
	if cur == nil {
		return
	}
	if msg.Fault != nil {
		s.handleFault(ctx, se, cur, msg.Fault)
		return
	}
	switch cur.Purpose {
	case "collect":
		se.CollectBuf = append(se.CollectBuf, msg.Params...)
		s.finishCollect(ctx, se)
	case "collect_part":
		se.CollectBuf = append(se.CollectBuf, msg.Params...)
		if !hasPurpose(se.Steps, "collect_part") {
			s.finishCollect(ctx, se)
		}
	case "settings", "settings_part":
		s.settingsDone(ctx, se, cur, "set", "")
	case "cfg_read":
		se.CfgBuf = append(se.CfgBuf, msg.Params...)
		s.readDone(ctx, se, cur)
	case "rec_add":
		s.recoveryAdded(ctx, se, cur, msg.Object)
	case "cfg_write":
		s.wrote(ctx, se, cur, msg.Status)
	case "pppoe_check":
		s.pppoeCheck(ctx, se, cur, msg.Params)
	case "factory_reset":
		_ = s.St.SetTask(ctx, cur.TaskID, "done", map[string]string{"message": "A CPE aceitou voltar ao padrão de fábrica. Ela só reaparece se ainda souber o endereço deste ACS."}, "")
	case "diag_start":
		_ = s.St.SetTask(ctx, cur.TaskID, "running", nil, "")
	case "diag_result":
		res := map[string]string{}
		for _, p := range msg.Params {
			res[strings.TrimPrefix(p.Name, cur.Prefix)] = p.Value
		}
		_ = s.St.SetTask(ctx, cur.TaskID, "done", res, "")
	case "reboot":
		_ = s.St.SetTask(ctx, cur.TaskID, "done", map[string]string{"message": "A CPE aceitou o pedido de reinício."}, "")
	}
}

func hasPurpose(steps []step, p string) bool {
	for _, s := range steps {
		if s.Purpose == p {
			return true
		}
	}
	return false
}

func (s *Server) handleFault(ctx context.Context, se *session, cur *step, f *cwmp.Fault) {
	switch cur.Purpose {
	case "collect":
		// CPE que não aceita vários caminhos parciais de uma vez: pede um por vez, ignorando os que ela não tem.
		var parts []step
		for _, n := range cur.Names {
			parts = append(parts, step{Kind: "gpv", Purpose: "collect_part", Names: []string{n}})
		}
		se.Steps = append(parts, se.Steps...)
	case "collect_part":
		if !hasPurpose(se.Steps, "collect_part") {
			s.finishCollect(ctx, se)
		}
	case "settings":
		// separa intervalo e credenciais: uma CPE pode aceitar um e recusar o outro
		var parts []step
		if cur.Interval > 0 {
			parts = append(parts, step{Kind: "spv", Purpose: "settings_part", Interval: cur.Interval, Values: filterVals(cur.Values, "PeriodicInform")})
		}
		if cur.CRUser != "" {
			parts = append(parts, step{Kind: "spv", Purpose: "settings_part", CRUser: cur.CRUser, CRPass: cur.CRPass, Values: filterVals(cur.Values, "ConnectionRequest")})
		}
		if len(parts) == 1 {
			s.settingsDone(ctx, se, cur, "refused", f.Error())
			return
		}
		se.Steps = append(parts, se.Steps...)
	case "settings_part":
		s.settingsDone(ctx, se, cur, "refused", f.Error())
	case "cfg_read":
		s.readDone(ctx, se, cur) // a CPE não tem esse caminho: segue com o que ela mostrou
	case "rec_mgmt":
		if !retryAlt(se, cur) {
			s.St.RecoveryNote(ctx, se.Recovery, "O roteador não aceitou o endereço e a senha do ACS ("+faultText(f)+"). A internet volta, mas ele não aparece no painel.")
		}
	case "cfg_write":
		if retryAlt(se, cur) {
			return
		}
		s.failTask(ctx, cur.TaskID, faultText(f), f.Code)
		if cur.Object != "" { // a conexão criada ficou vazia: não deixa sobra no aparelho
			se.Steps = append([]step{{Kind: "del", Purpose: "rec_del", Object: cur.Object}}, se.Steps...)
		}
	case "diag_start", "diag_result", "reboot", "rec_add", "factory_reset", "download":
		s.failTask(ctx, cur.TaskID, faultText(f), f.Code)
	}
}

func filterVals(vs []cwmp.ParameterValue, contains string) []cwmp.ParameterValue {
	var out []cwmp.ParameterValue
	for _, v := range vs {
		if strings.Contains(v.Name, contains) {
			out = append(out, v)
		}
	}
	return out
}

func (s *Server) settingsDone(ctx context.Context, se *session, cur *step, state, fault string) {
	m := model.Settings{Dev: se.Dev, Fault: fault}
	if cur.Interval > 0 {
		m.IntervalState, m.DesiredInterval = state, cur.Interval
		if state == "set" {
			m.InformInterval = cur.Interval
		}
	}
	if cur.CRUser != "" {
		m.ConnReqState = state
		if state == "set" {
			m.ConnReqUser, m.ConnReqPassEnc = cur.CRUser, cur.CRPass
		}
	}
	_ = s.Q.Publish(ctx, queue.MsgSettings, m)
}

var serialSafe = regexp.MustCompile(`[^A-Za-z0-9]`)

// finishCollect publica a coleta e decide as gravações da v1 (intervalo de informe e credenciais de Connection
// Request), que entram como próximo passo da sessão.
func (s *Server) finishCollect(ctx context.Context, se *session) {
	buf := se.CollectBuf
	se.CollectBuf = nil
	if len(buf) > maxParams {
		buf = buf[:maxParams]
	}
	if len(buf) > 0 {
		_ = s.Q.Publish(ctx, queue.MsgCollect, model.Collect{Dev: se.Dev, Params: buf, TS: time.Now().UTC(), DataModel: se.DataModel, Driver: se.Driver})
	}
	for _, id := range se.SyncTasks {
		_ = s.St.SetTask(ctx, id, "done", map[string]any{"message": "Coleta feita.", "parameters": len(buf)}, "")
	}
	se.SyncTasks = nil
	drv := s.Drivers.Get(se.Driver)
	if drv == nil || drv.Write == nil || len(buf) == 0 {
		return
	}
	res := drv.Extract(buf)
	st := step{Kind: "spv", Purpose: "settings"}
	if se.IntervalState != "refused" && drv.Write["inform_interval"] != "" {
		cur, _ := res.Int("inform_interval")
		d := se.DesiredInterval
		if cur <= 0 || absInt(int(cur)-d) > d*15/100 {
			st.Interval = d
			if en := drv.Write["inform_enable"]; en != "" {
				st.Values = append(st.Values, cwmp.ParameterValue{Name: en, Value: "true", Type: "boolean"})
			}
			st.Values = append(st.Values, cwmp.ParameterValue{Name: drv.Write["inform_interval"], Value: itoa(d), Type: "unsignedInt"})
		}
	}
	if se.ConnReqState != "set" && se.ConnReqState != "refused" && drv.Write["conn_req_user"] != "" && drv.Write["conn_req_pass"] != "" &&
		s.St.Get(ctx, store.KeyConnReqEnabled, "1") == "1" {
		user := store.DefaultConnReqUserP + strings.ToLower(serialSafe.ReplaceAllString(se.Dev.SerialNumber, ""))
		if len(user) > 32 {
			user = user[:32]
		}
		pass := secret.RandomString(24)
		st.CRUser, st.CRPass = user, s.St.Box.SealString(pass)
		st.Values = append(st.Values,
			cwmp.ParameterValue{Name: drv.Write["conn_req_user"], Value: user},
			cwmp.ParameterValue{Name: drv.Write["conn_req_pass"], Value: pass})
	}
	if len(st.Values) > 0 {
		se.Steps = append([]step{st}, se.Steps...)
	}
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// acquire pega uma vaga. Pedido de sessão já aberta (com cookie) espera até 5 s; sessão nova não espera.
func (s *Server) acquire(r *http.Request) bool {
	select {
	case s.slots <- struct{}{}:
		return true
	default:
	}
	if _, err := r.Cookie(cookieName); err != nil {
		return false
	}
	t := time.NewTimer(5 * time.Second)
	defer t.Stop()
	select {
	case s.slots <- struct{}{}:
		return true
	case <-t.C:
		return false
	case <-r.Context().Done():
		return false
	}
}

// busy responde 503 com Retry-After aleatório (30–300 s), para as CPEs não voltarem todas juntas.
func (s *Server) busy(w http.ResponseWriter, ip string) {
	n := s.Busy503.Add(1)
	now := time.Now().Unix()
	if last := s.lastBusyLog.Load(); now-last >= 60 && s.lastBusyLog.CompareAndSwap(last, now) {
		log.Printf("cwmp: limite de %d pedidos simultâneos atingido; respondendo 503 (total desde o início: %d, último %s)", cap(s.slots), n, ip)
	}
	w.Header().Set("Retry-After", strconv.Itoa(30+mrand.IntN(271)))
	http.Error(w, "ocupado, tente mais tarde", http.StatusServiceUnavailable)
}

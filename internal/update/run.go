package update

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Pasta da atualização, montada no container do painel (no servidor: <instalação>/atualizacao):
//
//	pedido/pedido     gravado pelo painel; o servidor lê, valida e apaga
//	estado/…          gravado só pelo servidor (root); o painel monta como somente leitura
//	   agente         existe = o servidor sabe atender pedidos do painel
//	   inicio alvo    quando começou (unix) e para qual versão
//	   saida.log      saída do instalador
//	   resultado      código de saída (só existe quando terminou)
//
// O install.sh grava o estado em toda atualização, inclusive nas pedidas pela Central: por isso o aviso "servidor
// atualizando" aparece para todos nos dois casos.

const (
	maxRun     = 40 * time.Minute // depois disso, sem resultado: a máquina reiniciou no meio
	maxPending = 3 * time.Minute  // o servidor pega o pedido em segundos
	logTail    = 64 << 10
)

// Step é uma etapa do instalador (linha ::step::) com as linhas dela.
type Step struct {
	Title string `json:"title"`
	State string `json:"state"` // ok | now | bad
	Lines []Line `json:"lines"`
}

// Line é uma linha da etapa.
type Line struct {
	Kind string `json:"kind"` // info | ok | error | ""
	Text string `json:"text"`
}

// Run é a última atualização (ou a que está rodando).
type Run struct {
	Running    bool       `json:"running"`
	Target     string     `json:"target"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	OK         bool       `json:"ok"`
	Error      string     `json:"error,omitempty"`
	Steps      []Step     `json:"steps"`
}

// Dir é a pasta da atualização ("" = instalação sem esse recurso).
type Dir string

func (d Dir) path(p ...string) string { return filepath.Join(append([]string{string(d)}, p...)...) }

func (d Dir) read(name string) string {
	b, err := os.ReadFile(d.path("estado", name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// Available: o servidor tem o serviço que atende os pedidos.
func (d Dir) Available() bool { return d != "" && d.read("agente") != "" }

func (d Dir) started() (time.Time, bool) {
	n, err := strconv.ParseInt(d.read("inicio"), 10, 64)
	return time.Unix(n, 0), err == nil
}

func (d Dir) pending() bool {
	fi, err := os.Stat(d.path("pedido", "pedido"))
	return err == nil && time.Since(fi.ModTime()) < maxPending
}

// Busy: há uma atualização rodando ou pedida.
func (d Dir) Busy() bool {
	if d == "" {
		return false
	}
	if d.pending() {
		return true
	}
	t, ok := d.started()
	return ok && d.read("resultado") == "" && time.Since(t) < maxRun
}

// Request grava o pedido (de uma vez só, com rename: o servidor nunca lê um pedido pela metade).
func (d Dir) Request(tag, token string) error {
	if !d.Available() {
		return errors.New("esta instalação não atualiza pelo painel: atualize pela Central ou com o instalador")
	}
	if d.Busy() {
		return errors.New("já há uma atualização em andamento")
	}
	if !ValidTag(tag) || (token != "" && !ValidToken(token)) {
		return errors.New("versão ou token inválido")
	}
	tmp := d.path("pedido", ".novo")
	body := "tag=" + tag + "\n"
	if token != "" {
		body += "token=" + token + "\n"
	}
	_ = os.Remove(tmp)
	if err := os.WriteFile(tmp, []byte(body), 0o600); err != nil {
		return errors.New("não consegui gravar o pedido de atualização no servidor")
	}
	if err := os.Rename(tmp, d.path("pedido", "pedido")); err != nil {
		return errors.New("não consegui gravar o pedido de atualização no servidor")
	}
	return nil
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

// Last lê a última atualização (nil = nunca houve).
func (d Dir) Last() *Run {
	if d == "" {
		return nil
	}
	if d.pending() {
		return &Run{Running: true, Steps: []Step{{Title: "Esperando o servidor pegar o pedido", State: "now", Lines: []Line{}}}}
	}
	t, ok := d.started()
	if !ok {
		return nil
	}
	r := &Run{StartedAt: &t, Target: d.read("alvo"), Running: d.Busy()}
	log := d.read("saida.log")
	if len(log) > logTail {
		log = log[len(log)-logTail:]
		if i := strings.IndexByte(log, '\n'); i >= 0 {
			log = log[i+1:]
		}
	}
	res := d.read("resultado")
	r.OK = res == "0"
	r.Steps, r.Error = parseLog(log, r.Running, r.OK)
	switch {
	case r.Running || r.OK:
		r.Error = ""
	case res == "":
		r.Error = "A atualização foi interrompida (o servidor reiniciou no meio?). Confira a versão e tente de novo."
	case r.Error == "":
		r.Error = "A atualização terminou com erro (código " + res + ")."
	}
	if fi, err := os.Stat(d.path("estado", "resultado")); err == nil && !r.Running {
		f := fi.ModTime()
		r.FinishedAt = &f
	}
	return r
}

// parseLog transforma os marcadores ::step:: ::info:: ::ok:: ::error:: em etapas. Devolve também o último erro.
func parseLog(log string, running, ok bool) ([]Step, string) {
	steps := []Step{}
	last := ""
	for _, l := range strings.Split(ansiRe.ReplaceAllString(log, ""), "\n") {
		l = strings.TrimRight(l, "\r ")
		if l == "" {
			continue
		}
		if t, is := strings.CutPrefix(l, "::step:: "); is {
			steps = append(steps, Step{Title: t, State: "ok", Lines: []Line{}})
			continue
		}
		ln := Line{Text: l}
		for _, k := range []string{"info", "ok", "error"} {
			if t, is := strings.CutPrefix(l, "::"+k+":: "); is {
				ln = Line{Kind: k, Text: t}
			}
		}
		if len(steps) == 0 {
			steps = append(steps, Step{Title: "Preparação", State: "ok", Lines: []Line{}})
		}
		s := &steps[len(steps)-1]
		if ln.Kind == "error" {
			s.State, last = "bad", ln.Text
		}
		s.Lines = append(s.Lines, ln)
	}
	if n := len(steps); n > 0 {
		if running {
			steps[n-1].State = "now"
		} else if !ok {
			steps[n-1].State = "bad"
		}
	}
	return steps, last
}

package update

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/buildinfo"
)

var errNotNew = errors.New("esta versão não está entre as novas: clique em Verificar agora")

// Checker guarda a última consulta ao GitHub (a API pública aceita 60 consultas por hora por IP).
type Checker struct {
	API, Repo string
	Dir       Dir
	// Token de leitura (repositório privado); "" = consulta pública.
	Token func(context.Context) string

	mu       sync.Mutex
	at       time.Time
	err      string
	releases []Release
}

// State é o que a tela mostra.
type State struct {
	Repo      string     `json:"repo"`
	Version   string     `json:"version"`
	Commit    string     `json:"commit"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	Error     string     `json:"error,omitempty"`
	New       []Release  `json:"new"` // mais novas que a instalada, da mais nova para a mais antiga
	CanUpdate bool       `json:"can_update"`
	HasToken  bool       `json:"has_token"`
	Run       *Run       `json:"run,omitempty"`
}

func (c *Checker) token(ctx context.Context) string {
	if c.Token == nil {
		return ""
	}
	return c.Token(ctx)
}

// TestToken consulta o GitHub com um token ainda não gravado.
func (c *Checker) TestToken(ctx context.Context, token string) error {
	if !ValidToken(token) {
		return errors.New("isto não parece um token do GitHub (ex.: github_pat_… ou ghp_…)")
	}
	cl, err := NewClient(c.API, c.Repo, token)
	if err != nil {
		return err
	}
	_, err = cl.Releases(ctx)
	return err
}

// Check consulta o GitHub agora.
func (c *Checker) Check(ctx context.Context) error {
	cl, err := NewClient(c.API, c.Repo, c.token(ctx))
	var rs []Release
	if err == nil {
		rs, err = cl.Releases(ctx)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = time.Now()
	c.err = ""
	if err != nil {
		c.err = err.Error()
		return err
	}
	c.releases = rs
	return nil
}

// Run consulta 1 minuto depois de subir e a cada 6 horas.
func (c *Checker) Run(ctx context.Context) {
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := c.Check(ctx); err != nil {
				log.Printf("atualizações: %v", err)
			}
			t.Reset(6 * time.Hour)
		}
	}
}

func (c *Checker) newer() []Release {
	out := []Release{}
	for _, r := range c.releases {
		if Newer(r.Version, buildinfo.Version) {
			out = append(out, r)
		}
	}
	return out
}

// State monta a tela com a última consulta.
func (c *Checker) State(ctx context.Context) State {
	hasToken := c.token(ctx) != ""
	c.mu.Lock()
	defer c.mu.Unlock()
	s := State{Repo: c.Repo, Version: buildinfo.Version, Commit: buildinfo.Commit, Error: c.err, New: c.newer(),
		CanUpdate: c.Dir.Available(), HasToken: hasToken, Run: c.Dir.Last()}
	if !c.at.IsZero() {
		at := c.at
		s.CheckedAt = &at
	}
	return s
}

// Latest é a versão mais nova que a instalada ("" = nenhuma ou ainda não consultado).
func (c *Checker) Latest() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n := c.newer(); len(n) > 0 {
		return n[0].Version
	}
	return ""
}

// Request pede ao servidor a atualização para uma das versões novas da última consulta.
func (c *Checker) Request(ctx context.Context, tag string) (*Release, error) {
	c.mu.Lock()
	var found *Release
	for _, r := range c.newer() {
		if r.Tag == tag {
			rr := r
			found = &rr
		}
	}
	c.mu.Unlock()
	if found == nil {
		return nil, errNotNew
	}
	return found, c.Dir.Request(tag, c.token(ctx))
}

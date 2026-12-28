package api

// Atualização pelo painel (Configurações → Atualização) e aviso de "servidor atualizando" para quem está logado.

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/buildinfo"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

// updating: há uma atualização rodando (pedida aqui ou pela Central).
func (s *Server) updating() bool { return s.Update != nil && s.Update.Dir.Busy() }

// updateGate segura as alterações enquanto o servidor atualiza: o que fosse gravado entre a cópia do banco e a troca
// da versão se perderia numa volta automática. Ler continua liberado.
func (s *Server) updateGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !strings.HasSuffix(r.URL.Path, "/auth/logout") && s.updating() {
			w.Header().Set("Retry-After", "60")
			fail(w, http.StatusServiceUnavailable, "updating", "O servidor está sendo atualizado. As alterações voltam em instantes.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// notice: consultada por todas as telas abertas.
func (s *Server) notice(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"updating": s.updating(), "version": buildinfo.Version, "commit": buildinfo.Commit})
}

func (s *Server) getUpdate(w http.ResponseWriter, r *http.Request) {
	if s.Update == nil {
		fail(w, 404, "not_found", "Atualização indisponível neste papel.")
		return
	}
	st := s.Update.State(r.Context())
	if st.CheckedAt == nil && !s.updating() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 25*time.Second)
		defer cancel()
		_ = s.Update.Check(ctx)
		st = s.Update.State(r.Context())
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) checkUpdate(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 25*time.Second)
	defer cancel()
	_ = s.Update.Check(ctx) // o erro vai no estado
	writeJSON(w, http.StatusOK, s.Update.State(r.Context()))
}

func (s *Server) startUpdate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Tag string `json:"tag"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	rel, err := s.Update.Request(r.Context(), in.Tag)
	if err != nil {
		s.audit(r, "system.update", nil, map[string]string{"tag": in.Tag}, "error", err.Error())
		msg := err.Error()
		fail(w, http.StatusConflict, "update", strings.ToUpper(msg[:1])+msg[1:]+".")
		return
	}
	s.audit(r, "system.update", nil, map[string]string{"from": buildinfo.Version, "to": rel.Version, "commit": rel.Commit}, "success", "")
	writeJSON(w, http.StatusAccepted, s.Update.State(r.Context()))
}

// putUpdateToken grava (depois de testar no GitHub) ou remove o token de leitura do repositório.
func (s *Server) putUpdateToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	in.Token = strings.TrimSpace(in.Token)
	if in.Token != "" {
		if err := s.Update.TestToken(ctx, in.Token); err != nil {
			msg := err.Error()
			fail(w, 400, "bad_token", strings.ToUpper(msg[:1])+msg[1:]+".")
			return
		}
	}
	if err := s.St.SetSecret(ctx, store.KeyUpdateToken, in.Token); err != nil {
		logErr("putUpdateToken", err)
		fail(w, 500, "db", "Não consegui gravar o token.")
		return
	}
	s.audit(r, "settings.update_token", nil, map[string]bool{"removed": in.Token == ""}, "success", "")
	_ = s.Update.Check(ctx)
	writeJSON(w, http.StatusOK, s.Update.State(ctx))
}

// Package api é o painel do QuasarACS (porta QACS_PANEL_ADDR): API JSON em /api/v1 e a interface web embutida.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/Kallebe-Assis/ServerACS/internal/buildinfo"
	"github.com/Kallebe-Assis/ServerACS/internal/cfgbackup"
	"github.com/Kallebe-Assis/ServerACS/internal/config"
	"github.com/Kallebe-Assis/ServerACS/internal/db"
	"github.com/Kallebe-Assis/ServerACS/internal/drivers"
	"github.com/Kallebe-Assis/ServerACS/internal/license"
	"github.com/Kallebe-Assis/ServerACS/internal/queue"
	"github.com/Kallebe-Assis/ServerACS/internal/secret"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
	"github.com/Kallebe-Assis/ServerACS/internal/system"
	"github.com/Kallebe-Assis/ServerACS/internal/update"
	"github.com/Kallebe-Assis/ServerACS/internal/web"
)

// Server do painel.
type Server struct {
	Cfg     *config.Config
	St      *store.Store
	Q       *queue.Q
	Lic     *license.Manager
	Drivers *drivers.Registry
	// OnACSChange: avisa a porta CWMP (mesmo processo) que as credenciais mudaram.
	OnACSChange func()

	loginLim limiter
	allow    panelAllow
	nqLim    limiter
	// Backup: backup de configuração para a Central (papel api); nil nos testes que não usam.
	Backup *cfgbackup.Runner
	// Update: versões no GitHub e atualização pelo painel; nil = recurso desligado.
	Update *update.Checker
}

type ctxKey int

const userKey ctxKey = 1

func userOf(r *http.Request) *User {
	u, _ := r.Context().Value(userKey).(*User)
	return u
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, errCode, msg string) {
	writeJSON(w, code, map[string]string{"error": errCode, "message": msg})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 2<<20))
	if err := dec.Decode(v); err != nil {
		return errors.New("JSON inválido")
	}
	return nil
}

// clientIP: RemoteAddr, ou X-Forwarded-For se o pedido veio de um proxy confiável (Caddy do domínio).
func (s *Server) clientIP(r *http.Request) string {
	host := r.RemoteAddr
	if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		a := ap.Addr().Unmap()
		host = a.String()
		for _, p := range s.Cfg.TrustedProxies {
			if p.Contains(a) {
				if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
					parts := strings.Split(xff, ",")
					return strings.TrimSpace(parts[len(parts)-1])
				}
			}
		}
	}
	return host
}

// Handler monta as rotas.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(recoverer)
	r.Use(securityHeaders)
	r.Use(deadline)
	r.Use(s.panelGate)
	r.Get("/api/health", s.health) // endereço padrão dos produtos Origem (monitor, Central, instalador)
	r.Head("/api/health", s.health)
	r.Route("/api/v1", func(r chi.Router) {
		notFound := func(w http.ResponseWriter, r *http.Request) {
			fail(w, http.StatusNotFound, "not_found", "Este endereço não existe nesta versão do sistema.")
		}
		r.NotFound(notFound)
		r.MethodNotAllowed(notFound)
		r.Get("/health", s.health)
		r.Get("/notice", s.notice)
		r.Get("/setup/status", s.setupStatus)
		r.Get("/license/status", s.licenseStatus)
		r.Group(func(r chi.Router) {
			r.Use(s.licenseGate)
			r.Use(s.updateGate)
			// NetQuasar: assinatura HMAC no lugar da sessão (netquasar.go)
			r.Get("/integrations/netquasar/cpe", s.nqCPE)
			r.Put("/integrations/netquasar/subscribers", s.nqSubscribers)
			r.Post("/setup", s.setup)
			r.Post("/auth/login", s.login)
			r.Post("/auth/logout", s.logout)
			r.Group(func(r chi.Router) {
				r.Use(s.requireUser)
				r.Get("/auth/me", s.me)
				r.Put("/auth/me", s.updateMe)
				r.Get("/auth/profile", s.profile)
				r.Delete("/auth/sessions/{id}", s.endSession)
				r.Post("/auth/password", s.changePassword)
				r.Post("/auth/2fa/setup", s.totpSetup)
				r.Post("/auth/2fa/enable", s.totpEnable)
				r.Post("/auth/2fa/disable", s.totpDisable)
				r.With(s.perm("settings.manage")).Post("/license/refresh", s.licenseRefresh)

				r.With(s.perm("cpes.view")).Get("/dashboard", s.dashboard)
				r.With(s.perm("cpes.view")).Get("/cpes", s.listCPEs)
				r.With(s.perm("cpes.view")).Get("/cpes/export", s.exportCPEs)
				r.With(s.perm("cpes.view")).Get("/cpes/lookup", s.cpeLookup)
				r.With(s.perm("cpes.view")).Get("/cpes/{id}", s.getCPE)
				r.With(s.perm("cpes.view")).Get("/cpes/{id}/metrics", s.cpeMetrics)
				r.With(s.perm("cpes.view")).Get("/cpes/{id}/events", s.cpeEvents)
				r.With(s.perm("cpes.view")).Get("/cpes/{id}/hosts", s.cpeHosts)
				r.With(s.perm("cpes.view")).Get("/cpes/{id}/tasks", s.cpeTasks)
				r.With(s.perm("cpes.tree")).Get("/cpes/{id}/params", s.cpeParams)
				r.With(s.perm("cpes.sync")).Post("/cpes/bulk-sync", s.bulkSync)
				r.With(s.perm("cpes.view")).Post("/cpes/{id}/tasks", s.createTask) // permissão por tipo dentro
				r.With(s.perm("cpes.view")).Put("/cpes/{id}/favorite", s.setFavorite(true))
				r.With(s.perm("cpes.view")).Delete("/cpes/{id}/favorite", s.setFavorite(false))
				r.With(s.perm("cpes.link")).Put("/cpes/{id}/notes", s.setNotes)
				r.With(s.perm("cpes.link")).Put("/cpes/{id}/link", s.linkCPE)
				r.With(s.perm("cpes.delete")).Delete("/cpes/{id}", s.deleteCPE)
				r.With(s.perm("field.use")).Get("/field/search", s.fieldSearch)

				r.With(s.perm("firmware.manage")).Get("/firmwares", s.listFirmwares)
				r.With(s.perm("firmware.manage")).Get("/firmwares/models", s.firmwareModels)
				r.With(s.perm("firmware.manage")).Post("/firmwares", s.uploadFirmware)
				r.With(s.perm("firmware.manage")).Delete("/firmwares/{fid}", s.deleteFirmware)
				r.With(s.perm("ztp.manage")).Get("/provisions", s.listProvisions)
				r.With(s.perm("ztp.manage")).Post("/provisions", s.saveProvision)
				r.With(s.perm("ztp.manage")).Put("/provisions/{pid}", s.saveProvision)
				r.With(s.perm("ztp.manage")).Delete("/provisions/{pid}", s.deleteProvision)
				r.With(s.perm("ztp.manage")).Post("/provisions/{pid}/apply", s.applyProvision)

				r.With(s.perm("recovery.manage")).Get("/recovery", s.listRecovery)
				r.With(s.perm("recovery.manage")).Get("/recovery/pending", s.pendingRecovery)
				r.With(s.perm("recovery.manage")).Post("/recovery/{rid}/release", s.releaseRecovery)
				r.With(s.perm("recovery.manage")).Post("/recovery/{rid}/cancel", s.cancelRecovery)
				r.With(s.perm("recovery.manage")).Post("/blocks", s.addBlock)
				r.With(s.perm("recovery.manage")).Delete("/blocks/{serial}", s.deleteBlock)
				r.With(s.perm("settings.manage")).Put("/recovery/network", s.putRecoveryNetwork)

				r.With(s.perm("cpes.view")).Get("/alerts", s.listAlerts)
				r.With(s.perm("cpes.view")).Get("/alerts/summary", s.alertSummary)
				r.With(s.perm("alerts.manage")).Post("/alerts/{id}/ack", s.ackAlert)
				r.With(s.perm("cpes.view")).Get("/alert-rules", s.listAlertRules)
				r.With(s.perm("alerts.manage")).Put("/alert-rules/{type}", s.putAlertRule)

				r.With(s.perm("cpes.view")).Get("/drivers", s.listDrivers)
				r.With(s.perm("drivers.manage")).Get("/drivers/{slug}/export", s.exportDriver)
				r.With(s.perm("drivers.manage")).Post("/drivers", s.importDrivers)
				r.With(s.perm("drivers.manage")).Delete("/drivers/{slug}", s.deleteDriver)

				r.With(s.perm("settings.manage")).Get("/settings/acs", s.getACSSettings)
				r.With(s.perm("settings.manage")).Put("/settings/acs", s.putACSSettings)
				r.With(s.perm("settings.manage")).Get("/adoption", s.adoption)
				r.With(s.perm("settings.manage")).Get("/settings/system", s.getSystemSettings)
				r.With(s.perm("settings.manage")).Put("/settings/system", s.putSystemSettings)
				if s.Update != nil {
					r.With(s.perm("settings.manage")).Get("/update", s.getUpdate)
					r.With(s.perm("settings.manage")).Post("/update/check", s.checkUpdate)
					r.With(s.perm("settings.manage")).Post("/update/start", s.startUpdate)
					r.With(s.perm("settings.manage")).Put("/update/token", s.putUpdateToken)
				}
				r.With(s.perm("settings.manage")).Get("/backup", s.getBackup)
				r.With(s.perm("settings.manage")).Put("/backup/s3", s.putBackupS3)
				r.With(s.perm("settings.manage")).Post("/backup/s3/test", s.testBackupS3)
				r.With(s.perm("settings.manage")).Get("/backup/s3/list", s.listBackupS3)
				r.With(s.perm("settings.manage")).Post("/backup/config/send", s.sendConfigBackup)
				r.With(s.perm("settings.manage")).Get("/backup/config/export", s.exportConfigBackup)
				r.With(s.perm("settings.manage")).Post("/backup/config/import", s.importConfigBackup)
				r.With(s.perm("settings.manage")).Get("/settings/netquasar", s.getNetQuasar)
				r.With(s.perm("settings.manage")).Put("/settings/netquasar", s.putNetQuasar)
				r.With(s.perm("settings.manage")).Post("/settings/netquasar/test", s.testNetQuasar)
				r.With(s.perm("users.manage")).Get("/users", s.listUsers)
				r.With(s.perm("users.manage")).Post("/users", s.createUser)
				r.With(s.perm("users.manage")).Put("/users/{id}", s.updateUser)
				r.With(s.perm("users.manage")).Get("/roles", s.listRoles)
				r.With(s.perm("users.manage")).Put("/roles/{id}", s.updateRole)
				r.With(s.perm("audit.view")).Get("/audit", s.listAudit)
				r.Get("/system", s.systemInfo)
			})
		})
	})
	r.Handle("/*", web.Handler())
	return r
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

// licenseGate: licença bloqueada → 403 license_blocked (o painel mostra a tela de bloqueio). A porta CWMP não
// passa por aqui: as CPEs continuam sendo atendidas.
func (s *Server) licenseGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.Lic.Allowed() {
			st := s.Lic.Status()
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "license_blocked", "message": st.Reason})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, err := s.sessionUser(r)
		if err != nil {
			logErr("sessão", err)
			fail(w, http.StatusServiceUnavailable, "db", msgDBDown)
			return
		}
		if u == nil {
			fail(w, http.StatusUnauthorized, "unauthenticated", "Faça login.")
			return
		}
		if r.Method != http.MethodGet && r.Header.Get("X-QACS") != "1" {
			// proteção extra contra CSRF (além do SameSite=Strict): só a interface manda este cabeçalho
			fail(w, http.StatusForbidden, "csrf", "Pedido sem o cabeçalho X-QACS.")
			return
		}
		if u.Require2FA && !u.TOTP && !strings.HasPrefix(r.URL.Path, "/api/v1/auth/") {
			fail(w, http.StatusForbidden, "2fa_required", "Seu perfil exige a verificação em duas etapas. Ligue-a em Minha conta para continuar.")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey, u)))
	})
}

func (s *Server) perm(p string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !userOf(r).Can(p) {
				fail(w, http.StatusForbidden, "forbidden", "Seu perfil não tem a permissão "+p+".")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (s *Server) audit(r *http.Request, action string, cpeID *string, v any, status, detail string) {
	name := ""
	if u := userOf(r); u != nil {
		name = u.Name + " <" + u.Email + ">"
	}
	s.St.Audit(r.Context(), "user", name, s.clientIP(r), action, cpeID, v, status, detail)
}

// ---- saúde, licença, configuração inicial ----

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	redis := make(chan error, 1) // ao mesmo tempo: o banco travado não pode gastar o prazo do Redis
	go func() {
		if s.Q == nil {
			redis <- nil
			return
		}
		redis <- s.Q.R.Ping(ctx).Err()
	}()
	out := map[string]any{"status": "ok", "version": buildinfo.Version, "commit": buildinfo.Commit, "role": s.Cfg.Role,
		"db": "ok", "redis": "ok", "updating": s.updating()}
	code := http.StatusOK
	if err := s.St.DB.Ping(ctx); err != nil {
		out["status"], out["db"] = "degraded", "indisponível"
		code = http.StatusServiceUnavailable
	}
	if <-redis != nil {
		out["status"], out["redis"] = "degraded", "indisponível"
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, out)
}

// needsSetup: nenhum usuário ainda. Banco sem resposta é erro, não "sem usuários": senão o painel ofereceria criar
// um administrador num servidor já em uso.
func (s *Server) needsSetup(ctx context.Context) (bool, error) {
	var n int
	err := s.St.DB.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return err == nil && n == 0, err
}

func (s *Server) setupStatus(w http.ResponseWriter, r *http.Request) {
	needs, err := s.needsSetup(r.Context())
	if err != nil {
		logErr("setupStatus", err)
		fail(w, http.StatusServiceUnavailable, "db", msgDBDown)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"needs_setup": needs, "version": buildinfo.Version})
}

func (s *Server) licenseStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Lic.Status())
}

func (s *Server) licenseRefresh(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	s.Lic.CheckNow(ctx)
	writeJSON(w, http.StatusOK, s.Lic.Status())
}

type setupIn struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

// setup cria o primeiro administrador e as credenciais ACS (roteiro D20: assistente no 1.º acesso).
func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var in setupIn
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	in.Name, in.Email = strings.TrimSpace(in.Name), strings.ToLower(strings.TrimSpace(in.Email))
	if in.Name == "" || !strings.Contains(in.Email, "@") {
		fail(w, 400, "bad_request", "Informe nome e e-mail.")
		return
	}
	hash, err := HashPassword(in.Password)
	if err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	ctx := r.Context()
	tx, err := s.St.DB.Begin(ctx)
	if err != nil {
		fail(w, 500, "db", "Banco indisponível.")
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `LOCK TABLE users IN EXCLUSIVE MODE`); err != nil {
		fail(w, 500, "db", "Banco indisponível.")
		return
	}
	var n int
	must(tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n))
	if n > 0 {
		fail(w, http.StatusConflict, "already_done", "A configuração inicial já foi feita. Entre com seu usuário.")
		return
	}
	var id int64
	if err := tx.QueryRow(ctx, `INSERT INTO users(name,email,password_hash,role_id)
		VALUES($1,$2,$3,(SELECT id FROM roles WHERE builtin='admin')) RETURNING id`, in.Name, in.Email, hash).Scan(&id); err != nil {
		fail(w, 500, "db", "Não consegui criar o usuário.")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		fail(w, 500, "db", "Não consegui criar o usuário.")
		return
	}
	if s.St.Get(ctx, store.KeyACSUser, "") == "" {
		must(s.St.Set(ctx, store.KeyACSUser, "acs"))
		must(s.St.SetSecret(ctx, store.KeyACSPass, secret.RandomString(20)))
		if s.OnACSChange != nil {
			s.OnACSChange()
		}
	}
	must(s.St.Set(ctx, store.KeySetupDone, "1"))
	s.St.Audit(ctx, "user", in.Name+" <"+in.Email+">", s.clientIP(r), "setup.first_admin", nil, nil, "success", "")
	_ = s.createSession(ctx, w, r, id)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type loginIn struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	TOTP     string `json:"totp"`
}

var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("qacs-dummy-password"), 12)

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.loginLim.allow(ip, 10, 10*time.Minute) {
		fail(w, http.StatusTooManyRequests, "rate_limited", "Muitas tentativas. Espere alguns minutos.")
		return
	}
	var in loginIn
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	ctx := r.Context()
	var id int64
	var hash string
	var active, totpOn bool
	var totpEnc []byte
	err := s.St.DB.QueryRow(ctx, `SELECT id, password_hash, active, totp_enabled, totp_secret_enc FROM users WHERE lower(email)=lower($1)`,
		strings.TrimSpace(in.Email)).Scan(&id, &hash, &active, &totpOn, &totpEnc)
	if err != nil && !isNoRows(err) {
		logErr("login", err)
		fail(w, http.StatusServiceUnavailable, "db", msgDBDown)
		return
	}
	if err != nil {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(in.Password)) // mesmo tempo com e sem usuário
		s.St.Audit(ctx, "user", in.Email, ip, "auth.login", nil, nil, "error", "usuário não existe")
		fail(w, http.StatusUnauthorized, "invalid_credentials", "E-mail ou senha incorretos.")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil || !active {
		s.St.Audit(ctx, "user", in.Email, ip, "auth.login", nil, nil, "error", "senha incorreta ou usuário inativo")
		fail(w, http.StatusUnauthorized, "invalid_credentials", "E-mail ou senha incorretos.")
		return
	}
	if totpOn {
		if strings.TrimSpace(in.TOTP) == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "totp_required", "message": "Digite o código do aplicativo autenticador."})
			return
		}
		sec, err := s.St.Box.OpenString(totpEnc)
		if err != nil || !TOTPValid(sec, in.TOTP) {
			s.St.Audit(ctx, "user", in.Email, ip, "auth.login", nil, nil, "error", "código 2FA inválido")
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "totp_invalid", "message": "Código do autenticador inválido."})
			return
		}
	}
	if err := s.createSession(ctx, w, r, id); err != nil {
		fail(w, 500, "db", "Não consegui abrir a sessão.")
		return
	}
	s.St.Audit(ctx, "user", in.Email, ip, "auth.login", nil, nil, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_, _ = s.St.DB.Exec(r.Context(), `DELETE FROM sessions WHERE token_hash=$1`, tokenHash(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, userOf(r))
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	u := userOf(r)
	var hash string
	must(s.St.DB.QueryRow(r.Context(), `SELECT password_hash FROM users WHERE id=$1`, u.ID).Scan(&hash))
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Current)) != nil {
		fail(w, 400, "invalid_password", "Senha atual incorreta.")
		return
	}
	nh, err := HashPassword(in.New)
	if err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	mustExec(s.St.DB.Exec(r.Context(), `UPDATE users SET password_hash=$2, updated_at=now() WHERE id=$1`, u.ID, nh))
	// quem estava dentro com a senha antiga sai; a sessão de quem trocou continua
	mustExec(s.St.DB.Exec(r.Context(), `DELETE FROM sessions WHERE user_id=$1 AND token_hash<>$2`, u.ID, currentSession(r)))
	s.audit(r, "user.password_changed", nil, nil, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) totpSetup(w http.ResponseWriter, r *http.Request) {
	u := userOf(r)
	if u.TOTP {
		fail(w, 400, "already_enabled", "A verificação em duas etapas já está ligada.")
		return
	}
	sec := NewTOTPSecret()
	mustExec(s.St.DB.Exec(r.Context(), `UPDATE users SET totp_secret_enc=$2 WHERE id=$1`, u.ID, s.St.Box.SealString(sec)))
	link := otpauthURL(sec, u.Email)
	writeJSON(w, http.StatusOK, map[string]string{"secret": sec, "otpauth_url": link, "qr": qrDataURL(link)})
}

func (s *Server) totpEnable(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	_ = decode(r, &in)
	u := userOf(r)
	var enc []byte
	_ = s.St.DB.QueryRow(r.Context(), `SELECT totp_secret_enc FROM users WHERE id=$1`, u.ID).Scan(&enc)
	sec, err := s.St.Box.OpenString(enc)
	if err != nil || !TOTPValid(sec, in.Code) {
		fail(w, 400, "totp_invalid", "Código inválido. Confira a hora do celular e tente de novo.")
		return
	}
	mustExec(s.St.DB.Exec(r.Context(), `UPDATE users SET totp_enabled=true, updated_at=now() WHERE id=$1`, u.ID))
	s.audit(r, "user.2fa_enabled", nil, nil, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) totpDisable(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	_ = decode(r, &in)
	u := userOf(r)
	if u.Require2FA {
		fail(w, 400, "2fa_required", "Seu perfil exige a verificação em duas etapas; ela não pode ser desligada.")
		return
	}
	var enc []byte
	must(s.St.DB.QueryRow(r.Context(), `SELECT totp_secret_enc FROM users WHERE id=$1`, u.ID).Scan(&enc))
	sec, err := s.St.Box.OpenString(enc)
	if err != nil || !TOTPValid(sec, in.Code) {
		fail(w, 400, "totp_invalid", "Código inválido.")
		return
	}
	mustExec(s.St.DB.Exec(r.Context(), `UPDATE users SET totp_enabled=false, totp_secret_enc=NULL, updated_at=now() WHERE id=$1`, u.ID))
	s.audit(r, "user.2fa_disabled", nil, nil, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- sistema e métricas do check-in ----

// Metrics: o que vai no check-in da Central (roteiro D16) e no painel.
func (s *Server) Metrics(ctx context.Context) map[string]any {
	m := map[string]any{"tier": s.Cfg.Tier}
	var total, online, critical, offline int64
	if err := s.St.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status='online'),
		count(*) FILTER (WHERE status='critical_signal'), count(*) FILTER (WHERE status='offline') FROM cpes`).
		Scan(&total, &online, &critical, &offline); err == nil {
		m["cpes_total"], m["cpes_online"], m["cpes_critical"], m["cpes_offline"] = total, online+critical, critical, offline
	}
	var unlinked, alertsOpen int64
	if err := s.St.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM cpes WHERE subscriber_id IS NULL),
		(SELECT count(*) FROM alerts WHERE status='open')`).Scan(&unlinked, &alertsOpen); err == nil {
		m["cpes_unlinked"], m["alerts_open"] = unlinked, alertsOpen
	}
	if s.Update != nil {
		m["update_available"] = s.Update.Latest()
	}
	m["disk_guard"] = s.St.Get(ctx, store.KeyDiskGuard, "0") == "1"
	if s.Q != nil {
		rctx, cancel := context.WithTimeout(ctx, 2*time.Second) // Redis fora não pode travar o Painel
		m["informs_per_min"] = s.Q.InformsPerMinute(rctx)
		m["queue_backlog"] = s.Q.Backlog(rctx)
		cancel()
	}
	if t, f, err := system.Disk(s.Cfg.DataDir); err == nil && t > 0 {
		m["disk_free_pct"] = int(f * 100 / t)
	}
	return m
}

func (s *Server) systemInfo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	out := map[string]any{
		"version": buildinfo.Version, "commit": buildinfo.Commit, "build_date": buildinfo.BuildDate,
		"role": s.Cfg.Role, "migration": db.LastMigration(ctx, s.St.DB), "metrics": s.Metrics(ctx),
		"cwmp_addr": s.Cfg.CWMPAddr, "cwmp_tls": s.Cfg.CWMPTLSAddr != "",
	}
	nets := make([]string, 0, len(s.Cfg.Networks()))
	for _, p := range s.Cfg.Networks() {
		nets = append(nets, p.String())
	}
	out["cpe_networks"] = nets
	writeJSON(w, http.StatusOK, out)
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

func logErr(where string, err error) {
	if err != nil {
		log.Printf("api: %s: %v", where, err)
	}
}

func decodeBytes(b []byte, v any) error {
	if err := json.Unmarshal(b, v); err != nil {
		return errors.New("JSON inválido")
	}
	return nil
}

package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"rsc.io/qr"
)

// Minha conta: dados, aparência, sessões abertas e atividade do próprio usuário.

func currentSession(r *http.Request) string {
	if c, err := r.Cookie(sessionCookie); err == nil {
		return tokenHash(c.Value)
	}
	return ""
}

// profile: GET /auth/profile
func (s *Server) profile(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userOf(r)
	var created time.Time
	if err := s.St.DB.QueryRow(ctx, `SELECT created_at FROM users WHERE id=$1`, u.ID).Scan(&created); err != nil {
		logErr("profile", err)
		fail(w, http.StatusServiceUnavailable, "db", msgDBDown)
		return
	}
	var sessions, activity []byte
	// o identificador é só o começo do hash do cookie: serve para encerrar a sessão, não para entrar com ela
	if err := s.St.DB.QueryRow(ctx, `SELECT COALESCE(jsonb_agg(to_jsonb(x)), '[]'::jsonb) FROM (
		SELECT left(token_hash,16) AS id, ip, user_agent, created_at, last_seen, token_hash=$2 AS current FROM sessions
		WHERE user_id=$1 AND expires_at > now() ORDER BY token_hash=$2 DESC, last_seen DESC LIMIT 50) x`, u.ID, currentSession(r)).Scan(&sessions); err != nil {
		logErr("profile", err)
		fail(w, http.StatusServiceUnavailable, "db", msgDBDown)
		return
	}
	if err := s.St.DB.QueryRow(ctx, `SELECT COALESCE(jsonb_agg(to_jsonb(x)), '[]'::jsonb) FROM (
		SELECT a.id, a.ip, a.action, a.cpe_id, c.serial_number, a.new_value, a.status, a.error_detail, a.created_at
		FROM audit_logs a LEFT JOIN cpes c ON c.id=a.cpe_id
		WHERE a.actor_type='user' AND (lower(a.actor_name)=lower($1) OR right(a.actor_name, length($1)+2) = '<' || $1 || '>')
		ORDER BY a.id DESC LIMIT 30) x`, u.Email).Scan(&activity); err != nil {
		logErr("profile", err)
		activity = []byte("[]")
	}
	writeJSON(w, http.StatusOK, map[string]any{"created_at": created, "sessions": json.RawMessage(sessions), "activity": json.RawMessage(activity)})
}

// updateMe: PUT /auth/me {"name","theme"} — só os campos enviados mudam.
func (s *Server) updateMe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name  *string `json:"name"`
		Theme *string `json:"theme"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	u := userOf(r)
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" || len([]rune(n)) > 80 {
			fail(w, 400, "bad_request", "O nome precisa ter de 1 a 80 letras.")
			return
		}
		mustExec(s.St.DB.Exec(r.Context(), `UPDATE users SET name=$2, updated_at=now() WHERE id=$1`, u.ID, n))
		s.audit(r, "user.profile", nil, map[string]string{"name": n}, "success", "")
	}
	if in.Theme != nil {
		if *in.Theme != "" && *in.Theme != "light" && *in.Theme != "dark" {
			fail(w, 400, "bad_request", "Aparência desconhecida.")
			return
		}
		mustExec(s.St.DB.Exec(r.Context(), `UPDATE users SET theme=$2 WHERE id=$1`, u.ID, *in.Theme))
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// endSession: DELETE /auth/sessions/{id} — "others" encerra todas menos a atual.
func (s *Server) endSession(w http.ResponseWriter, r *http.Request) {
	id, u := chi.URLParam(r, "id"), userOf(r)
	q, args := `DELETE FROM sessions WHERE user_id=$1 AND token_hash<>$2`, []any{u.ID, currentSession(r)}
	if id != "others" {
		q += ` AND left(token_hash,16)=$3`
		args = append(args, id)
	}
	n := mustExec(s.St.DB.Exec(r.Context(), q, args...)).RowsAffected()
	if n == 0 && id != "others" {
		fail(w, 404, "not_found", "Esta sessão já tinha sido encerrada.")
		return
	}
	s.audit(r, "user.sessions_ended", nil, map[string]int64{"sessions": n}, "success", "")
	writeJSON(w, http.StatusOK, map[string]int64{"ended": n})
}

// qrDataURL: QR code do cadastro no aplicativo autenticador ("" se não couber; a chave digitada continua valendo).
func qrDataURL(text string) string {
	c, err := qr.Encode(text, qr.M)
	if err != nil {
		return ""
	}
	c.Scale = 6
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(c.PNG())
}

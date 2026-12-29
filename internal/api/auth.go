package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookie = "qacs_session"
	sessionTTL    = 12 * time.Hour
)

// User é o usuário logado (com as permissões do perfil).
type User struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	Email       string   `json:"email"`
	RoleID      int64    `json:"role_id"`
	RoleName    string   `json:"role_name"`
	RoleBuiltin string   `json:"role_builtin"`
	Permissions []string `json:"permissions"`
	TOTP        bool     `json:"totp_enabled"`
	Require2FA  bool     `json:"require_2fa"`
	Theme       string   `json:"theme"`
}

// Can diz se o usuário tem a permissão.
func (u *User) Can(p string) bool {
	if u == nil {
		return false
	}
	for _, x := range u.Permissions {
		if x == p {
			return true
		}
	}
	return false
}

// HashPassword: bcrypt custo 12.
func HashPassword(p string) (string, error) {
	if len(p) < 8 {
		return "", errors.New("a senha precisa de pelo menos 8 caracteres")
	}
	if len(p) > 72 {
		return "", errors.New("senha longa demais (máximo 72 caracteres)")
	}
	b, err := bcrypt.GenerateFromPassword([]byte(p), 12)
	return string(b), err
}

func tokenHash(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) createSession(ctx context.Context, w http.ResponseWriter, r *http.Request, userID int64) error {
	tok := randomToken()
	_, err := s.St.DB.Exec(ctx, `INSERT INTO sessions(token_hash,user_id,ip,user_agent,expires_at) VALUES($1,$2,$3,$4,$5)`,
		tokenHash(tok), userID, s.clientIP(r), truncate(r.UserAgent(), 300), time.Now().Add(sessionTTL))
	if err != nil {
		return err
	}
	_, _ = s.St.DB.Exec(ctx, `UPDATE users SET last_login_at=now(), last_login_ip=$2 WHERE id=$1`, userID, s.clientIP(r))
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"), MaxAge: int(sessionTTL.Seconds())})
	return nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

const userCols = `u.id, u.name, u.email, u.role_id, r.name, r.builtin, r.permissions, u.totp_enabled, r.require_2fa, u.theme`

func scanUser(row pgx.Row) (*User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Name, &u.Email, &u.RoleID, &u.RoleName, &u.RoleBuiltin, &u.Permissions, &u.TOTP, &u.Require2FA, &u.Theme)
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// sessionUser devolve o usuário do cookie (nil se não há sessão válida; erro = o banco não respondeu, que não é o
// mesmo que estar deslogado). Renova o vencimento (janela deslizante).
func (s *Server) sessionUser(r *http.Request) (*User, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || len(c.Value) != 64 {
		return nil, nil
	}
	ctx := r.Context()
	h := tokenHash(c.Value)
	u, err := scanUser(s.St.DB.QueryRow(ctx, `SELECT `+userCols+` FROM sessions s JOIN users u ON u.id=s.user_id JOIN roles r ON r.id=u.role_id
		WHERE s.token_hash=$1 AND s.expires_at > now() AND u.active`, h))
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_, _ = s.St.DB.Exec(ctx, `UPDATE sessions SET last_seen=now(), expires_at=$2 WHERE token_hash=$1 AND last_seen < now() - interval '1 minute'`,
		h, time.Now().Add(sessionTTL))
	return u, nil
}

// ---- limite de tentativas de login (por IP) ----

type limiter struct {
	mu sync.Mutex
	m  map[string][]time.Time
}

func (l *limiter) allow(key string, max int, win time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil || len(l.m) > 10000 {
		l.m = map[string][]time.Time{}
	}
	now := time.Now()
	var keep []time.Time
	for _, t := range l.m[key] {
		if now.Sub(t) < win {
			keep = append(keep, t)
		}
	}
	if len(keep) >= max {
		l.m[key] = keep
		return false
	}
	l.m[key] = append(keep, now)
	return true
}

// ---- TOTP (RFC 6238: SHA-1, 30 s, 6 dígitos, ±1 janela) ----

// NewTOTPSecret gera um segredo base32.
func NewTOTPSecret() string {
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
}

// TOTPCode calcula o código de um instante.
func TOTPCode(secret string, t time.Time) (string, error) {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.ReplaceAll(secret, " ", "")))
	if err != nil {
		return "", err
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(t.Unix()/30))
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := (binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff) % 1000000
	return fmt.Sprintf("%06d", code), nil
}

// TOTPValid confere o código (aceita a janela anterior e a próxima).
func TOTPValid(secret, code string) bool {
	code = strings.TrimSpace(code)
	if len(code) != 6 {
		return false
	}
	now := time.Now()
	for _, d := range []time.Duration{0, -30 * time.Second, 30 * time.Second} {
		if c, err := TOTPCode(secret, now.Add(d)); err == nil && hmac.Equal([]byte(c), []byte(code)) {
			return true
		}
	}
	return false
}

func otpauthURL(secret, email string) string {
	return "otpauth://totp/" + url.PathEscape("QuasarACS:"+email) + "?secret=" + secret + "&issuer=QuasarACS&digits=6&period=30"
}

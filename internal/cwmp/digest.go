package cwmp

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Realm das credenciais ACS (aparece na CPE ao configurar).
const Realm = "QuasarACS"

// nonceTTL: quanto tempo um desafio Digest vale. Sem estado: o nonce é assinado (vale em qualquer nó cwmp).
const nonceTTL = 5 * time.Minute

// Auth confere as credenciais ACS que a CPE manda (Digest MD5 com qop=auth; Basic só se permitido nas
// configurações, para CPEs antigas). User/Pass vazios = sem autenticação (instalação nova antes do assistente).
type Auth struct {
	User, Pass string
	AllowBasic bool
	Secret     []byte // assina os nonces
}

func (a *Auth) nonce(now time.Time) string {
	ts := strconv.FormatInt(now.Unix(), 10)
	mac := hmac.New(sha256.New, a.Secret)
	mac.Write([]byte(ts))
	return base64.RawURLEncoding.EncodeToString([]byte(ts + ":" + hex.EncodeToString(mac.Sum(nil))[:24]))
}

func (a *Auth) nonceOK(n string, now time.Time) bool {
	raw, err := base64.RawURLEncoding.DecodeString(n)
	if err != nil {
		return false
	}
	ts, sig, ok := strings.Cut(string(raw), ":")
	if !ok {
		return false
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	t := time.Unix(sec, 0)
	if now.Sub(t) > nonceTTL || t.Sub(now) > time.Minute {
		return false
	}
	mac := hmac.New(sha256.New, a.Secret)
	mac.Write([]byte(ts))
	return subtle.ConstantTimeCompare([]byte(sig), []byte(hex.EncodeToString(mac.Sum(nil))[:24])) == 1
}

// Challenge escreve o 401 com o desafio Digest (e Basic, se permitido).
func (a *Auth) Challenge(w http.ResponseWriter) {
	w.Header().Add("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", qop="auth", nonce="%s", opaque="%s", algorithm=MD5`,
		Realm, a.nonce(time.Now()), hex.EncodeToString([]byte(Realm))))
	if a.AllowBasic {
		w.Header().Add("WWW-Authenticate", `Basic realm="`+Realm+`"`)
	}
	w.WriteHeader(http.StatusUnauthorized)
}

// Check devolve true se o pedido traz credenciais válidas (ou se a autenticação está desligada).
func (a *Auth) Check(r *http.Request) bool {
	if a.User == "" && a.Pass == "" {
		return true
	}
	h := r.Header.Get("Authorization")
	switch {
	case strings.HasPrefix(h, "Digest "):
		return a.checkDigest(r.Method, h[len("Digest "):])
	case strings.HasPrefix(h, "Basic ") && a.AllowBasic:
		u, p, ok := r.BasicAuth()
		return ok && subtle.ConstantTimeCompare([]byte(u), []byte(a.User)) == 1 && subtle.ConstantTimeCompare([]byte(p), []byte(a.Pass)) == 1
	}
	return false
}

// Why explica, em palavras para quem configura a CPE, por que Check recusou o pedido. "" = nada a dizer (desafio
// vencido: a CPE repete sozinha). noCreds = a CPE não mandou credencial nenhuma, o que é normal no primeiro pedido.
func (a *Auth) Why(r *http.Request) (why string, noCreds bool) {
	h := r.Header.Get("Authorization")
	user := ""
	switch {
	case h == "":
		return "chamou sem usuário e senha do ACS", true
	case strings.HasPrefix(h, "Digest "):
		f := ParseAuthParams(h[len("Digest "):])
		if f["realm"] != Realm || !a.nonceOK(f["nonce"], time.Now()) {
			return "", false
		}
		user = f["username"]
	case strings.HasPrefix(h, "Basic "):
		if !a.AllowBasic {
			return "a CPE usa autenticação Basic, que está desligada nos ajustes da Adoção", false
		}
		user, _, _ = r.BasicAuth()
	default:
		return "tipo de autenticação desconhecido", false
	}
	if user != a.User {
		return "usuário do ACS errado", false
	}
	return "senha do ACS errada", false
}

func (a *Auth) checkDigest(method, h string) bool {
	f := ParseAuthParams(h)
	if f["username"] != a.User || f["realm"] != Realm || !a.nonceOK(f["nonce"], time.Now()) {
		return false
	}
	if alg := strings.ToUpper(f["algorithm"]); alg != "" && alg != "MD5" {
		return false
	}
	ha1 := md5hex(a.User + ":" + Realm + ":" + a.Pass)
	ha2 := md5hex(method + ":" + f["uri"])
	var want string
	if f["qop"] != "" {
		want = md5hex(ha1 + ":" + f["nonce"] + ":" + f["nc"] + ":" + f["cnonce"] + ":" + f["qop"] + ":" + ha2)
	} else {
		want = md5hex(ha1 + ":" + f["nonce"] + ":" + ha2) // RFC 2069 (CPEs antigas)
	}
	return subtle.ConstantTimeCompare([]byte(strings.ToLower(f["response"])), []byte(want)) == 1
}

func md5hex(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

// ParseAuthParams lê `chave="valor", chave=valor` de um cabeçalho Digest.
func ParseAuthParams(s string) map[string]string {
	out := map[string]string{}
	for len(s) > 0 {
		s = strings.TrimLeft(s, " ,\t")
		eq := strings.IndexByte(s, '=')
		if eq < 0 {
			break
		}
		k := strings.ToLower(strings.TrimSpace(s[:eq]))
		s = s[eq+1:]
		var v string
		if strings.HasPrefix(s, `"`) {
			s = s[1:]
			var b strings.Builder
			for i := 0; i < len(s); i++ {
				if s[i] == '\\' && i+1 < len(s) {
					i++
					b.WriteByte(s[i])
					continue
				}
				if s[i] == '"' {
					s = s[i+1:]
					break
				}
				b.WriteByte(s[i])
				if i == len(s)-1 {
					s = ""
				}
			}
			v = b.String()
		} else {
			end := strings.IndexByte(s, ',')
			if end < 0 {
				end = len(s)
			}
			v = strings.TrimSpace(s[:end])
			s = s[end:]
		}
		out[k] = v
	}
	return out
}

// DigestAuthorization monta o cabeçalho Authorization de um cliente Digest (Connection Request do ACS para a CPE).
func DigestAuthorization(challenge, method, uri, user, pass string) string {
	f := ParseAuthParams(strings.TrimPrefix(challenge, "Digest "))
	cb := make([]byte, 8)
	_, _ = rand.Read(cb)
	cnonce := hex.EncodeToString(cb)
	ha1 := md5hex(user + ":" + f["realm"] + ":" + pass)
	ha2 := md5hex(method + ":" + uri)
	qop := ""
	for _, q := range strings.Split(f["qop"], ",") {
		if strings.TrimSpace(q) == "auth" {
			qop = "auth"
		}
	}
	var resp string
	if qop != "" {
		resp = md5hex(ha1 + ":" + f["nonce"] + ":00000001:" + cnonce + ":auth:" + ha2)
	} else {
		resp = md5hex(ha1 + ":" + f["nonce"] + ":" + ha2)
	}
	h := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", response="%s"`, user, f["realm"], f["nonce"], uri, resp)
	if f["opaque"] != "" {
		h += fmt.Sprintf(`, opaque="%s"`, f["opaque"])
	}
	if qop != "" {
		h += fmt.Sprintf(`, qop=auth, nc=00000001, cnonce="%s"`, cnonce)
	}
	if f["algorithm"] != "" {
		h += ", algorithm=" + f["algorithm"]
	}
	return h
}

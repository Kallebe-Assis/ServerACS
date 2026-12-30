package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Gravações pedidas pelo usuário nunca podem falhar caladas: must/mustExec interrompem o pedido e o recoverer
// responde que a alteração não foi salva, em vez de um "ok" falso.

type saveError struct{ err error }

func must(err error) {
	if err != nil {
		panic(saveError{err})
	}
}

func mustExec(tag pgconn.CommandTag, err error) pgconn.CommandTag {
	must(err)
	return tag
}

const (
	msgNotSaved = "O banco de dados não confirmou a alteração. Confira se ela foi salva antes de tentar de novo."
	msgDBDown   = "O banco de dados não respondeu. Tente de novo em instantes."
)

// recoverer transforma qualquer falha inesperada numa resposta que a interface sabe mostrar. O detalhe técnico vai
// só para o log do servidor.
func recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			x := recover()
			if x == nil {
				return
			}
			if x == http.ErrAbortHandler {
				panic(x)
			}
			if e, ok := x.(saveError); ok {
				if r.Method == http.MethodGet || r.Method == http.MethodHead {
					log.Printf("api: %s %s: não leu: %v", r.Method, r.URL.Path, e.err)
					fail(w, http.StatusServiceUnavailable, "db", msgDBDown)
					return
				}
				log.Printf("api: %s %s: não gravou: %v", r.Method, r.URL.Path, e.err)
				fail(w, http.StatusServiceUnavailable, "not_saved", msgNotSaved)
				return
			}
			log.Printf("api: %s %s: falha inesperada: %v\n%s", r.Method, r.URL.Path, x, debug.Stack())
			fail(w, http.StatusInternalServerError, "internal", "O servidor encontrou um erro inesperado neste pedido. O registro ficou no log do servidor.")
		}()
		next.ServeHTTP(w, r)
	})
}

// requestLimit: com o banco travado (disco parado, por exemplo) o pedido ficaria pendurado para sempre; assim a pessoa
// recebe a explicação. Ficam de fora os que demoram de propósito.
const requestLimit = 20 * time.Second

func deadline(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/api/v1")
		if p == "/firmwares" && r.Method == http.MethodPost || p == "/cpes/export" || p == "/setup" || p == "/settings/netquasar/test" || p == "/license/refresh" ||
			strings.HasPrefix(p, "/backup") || strings.HasPrefix(p, "/update") {
			next.ServeHTTP(w, r)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), requestLimit)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// pgCode devolve o código de erro do PostgreSQL ("" se não for um erro dele): 23505 = repetido, 23503 = referência.
func pgCode(err error) string {
	var e *pgconn.PgError
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

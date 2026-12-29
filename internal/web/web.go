// Package web serve a interface do painel (HTML/JS/CSS embutidos no binário, sem build de front-end).
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed dist
var distFS embed.FS

// Handler serve os arquivos; qualquer caminho desconhecido (rotas da interface, /campo) devolve o index.html.
func Handler() http.Handler {
	sub, _ := fs.Sub(distFS, "dist")
	files := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r) // a API nunca responde com a página do painel
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if f, err := sub.Open(p); err == nil {
				f.Close()
				w.Header().Set("Cache-Control", "no-cache")
				if strings.HasSuffix(p, ".png") {
					w.Header().Set("Cache-Control", "public, max-age=86400")
				}
				files.ServeHTTP(w, r)
				return
			}
		}
		b, _ := fs.ReadFile(sub, "index.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(b)
	})
}

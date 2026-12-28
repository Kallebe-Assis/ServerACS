package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/buildinfo"
)

const goodToken = "github_pat_0123456789abcdefghij"

// fakeGitHub imita a API: privado exige token; o download redireciona para outro endereço, como o GitHub faz.
func fakeGitHub(t *testing.T, private bool, digest string) *httptest.Server {
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("o token foi repassado para o servidor de download")
		}
		_, _ = w.Write([]byte("conteudo"))
	}))
	t.Cleanup(cdn.Close)
	cdnURL := strings.Replace(cdn.URL, "127.0.0.1", "localhost", 1)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth != "" && auth != "Bearer "+goodToken {
			w.WriteHeader(401)
			return
		}
		if private && auth == "" {
			w.WriteHeader(404)
			return
		}
		rel := func(tag, ver, body string) map[string]any {
			a := func(kind string) map[string]any {
				return map[string]any{"name": "quasaracs-" + ver + "-" + kind + ".tar.gz", "url": srv.URL + "/repos/x/y/releases/assets/1", "size": 8, "state": "uploaded", "digest": digest}
			}
			return map[string]any{"tag_name": tag, "body": body, "published_at": time.Now(), "assets": []any{a("installer"), a("image")}}
		}
		switch r.URL.Path {
		case "/repos/x/y/releases":
			_ = json.NewEncoder(w).Encode([]any{rel("build-aaaaaaa", "0.3.9", "Correção A\n\ndetalhe"), rel("build-bbbbbbb", "0.3.10", "Novidade B"),
				rel("build-ccccccc", "0.3.11", "só texto [sem versão]"), rel("outra-coisa", "9.9.9", "x")})
		case "/repos/x/y/releases/tags/build-bbbbbbb":
			_ = json.NewEncoder(w).Encode(rel("build-bbbbbbb", "0.3.10", "Novidade B"))
		case "/repos/x/y/releases/assets/1":
			http.Redirect(w, r, cdnURL+"/arquivo", http.StatusFound)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestReleasesPublicAndPrivate(t *testing.T) {
	ctx := context.Background()
	c, _ := NewClient(fakeGitHub(t, false, "").URL, "x/y", "")
	rs, err := c.Releases(ctx)
	if err != nil || len(rs) != 2 || rs[0].Version != "0.3.10" || rs[0].Title != "Novidade B" || rs[1].Commit != "aaaaaaa" {
		t.Fatalf("lista: %+v %v", rs, err)
	}
	priv := fakeGitHub(t, true, "").URL
	for tok, want := range map[string]string{"": "privado", "ghp_errado0123456789012345": "recusou o token", goodToken: ""} {
		c, _ = NewClient(priv, "x/y", tok)
		_, err = c.Releases(ctx)
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Fatalf("token %q: %v", tok, err)
		}
	}
	if _, err := NewClient("", "x/y/../z", ""); err == nil {
		t.Fatal("repositório inválido aceito")
	}
}

func TestFetchChecksDigest(t *testing.T) {
	sum := sha256.Sum256([]byte("conteudo"))
	good := "sha256:" + hex.EncodeToString(sum[:])
	dir := t.TempDir()
	c, _ := NewClient(fakeGitHub(t, true, good).URL, "x/y", goodToken)
	r, err := c.Fetch(context.Background(), "build-bbbbbbb", dir)
	if err != nil || r.Version != "0.3.10" || r.Commit != "bbbbbbb" {
		t.Fatalf("fetch: %+v %v", r, err)
	}
	for _, f := range []string{"installer.tar.gz", "image.tar.gz"} {
		if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != "conteudo" {
			t.Fatalf("%s: %q", f, b)
		}
	}
	c, _ = NewClient(fakeGitHub(t, false, "sha256:"+strings.Repeat("0", 64)).URL, "x/y", "")
	if _, err := c.Fetch(context.Background(), "build-bbbbbbb", dir); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("arquivo adulterado aceito: %v", err)
	}
	if _, err := c.Fetch(context.Background(), "../../x", dir); err == nil {
		t.Fatal("tag inválida aceita")
	}
}

func TestNewer(t *testing.T) {
	for _, x := range []struct {
		a, b string
		want bool
	}{{"0.3.10", "0.3.9", true}, {"0.3.9", "0.3.10", false}, {"0.3.3", "0.2.0-e48c83a", true}, {"0.3.3", "0.3.3", false}, {"0.3.3", "dev", true}, {"dev", "0.3.3", false}} {
		if Newer(x.a, x.b) != x.want {
			t.Errorf("Newer(%s,%s)", x.a, x.b)
		}
	}
}

func TestRequestAndRun(t *testing.T) {
	dir := t.TempDir()
	d := Dir(dir)
	_ = os.MkdirAll(filepath.Join(dir, "estado"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "pedido"), 0o755)
	put := func(n, v string) { _ = os.WriteFile(filepath.Join(dir, "estado", n), []byte(v+"\n"), 0o644) }
	if d.Available() || d.Request("build-bbbbbbb", "") == nil {
		t.Fatal("sem o serviço no servidor não pode pedir")
	}
	put("agente", "1")
	if d.Request("build-bbbbbbb\ntag=x", "") == nil || d.Request("build-bbbbbbb", "x\ny") == nil {
		t.Fatal("pedido com quebra de linha aceito")
	}
	old := buildinfo.Version
	buildinfo.Version = "0.3.9"
	defer func() { buildinfo.Version = old }()
	ck := &Checker{API: fakeGitHub(t, false, "").URL, Repo: "x/y", Dir: d}
	if err := ck.Check(context.Background()); err != nil || ck.Latest() != "0.3.10" {
		t.Fatalf("check: %v %q", err, ck.Latest())
	}
	if _, err := ck.Request(context.Background(), "build-aaaaaaa"); err == nil {
		t.Fatal("a versão já instalada foi aceita")
	}
	if _, err := ck.Request(context.Background(), "build-bbbbbbb"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "pedido", "pedido"))
	if string(b) != "tag=build-bbbbbbb\n" || !d.Busy() || !d.Last().Running {
		t.Fatalf("pedido %q", b)
	}
	if d.Request("build-bbbbbbb", "") == nil {
		t.Fatal("dois pedidos ao mesmo tempo")
	}
	// o servidor pegou o pedido
	_ = os.Remove(filepath.Join(dir, "pedido", "pedido"))
	put("inicio", strconv.FormatInt(time.Now().Unix(), 10))
	put("alvo", "0.3.10")
	put("saida.log", "::step:: Baixando\n::ok:: baixou\n::step:: Trocando os containers\nlinha")
	r := d.Last()
	if !r.Running || len(r.Steps) != 2 || r.Steps[0].State != "ok" || r.Steps[1].State != "now" || r.Target != "0.3.10" {
		t.Fatalf("andamento %+v", r)
	}
	put("resultado", "1")
	put("saida.log", "::step:: Trocando\n::error:: não subiu\n::step:: Voltando para a versão anterior\n::error:: voltou para 0.3.9")
	if r = d.Last(); r.Running || r.OK || r.Error != "voltou para 0.3.9" || d.Busy() {
		t.Fatalf("falha %+v", r)
	}
	put("resultado", "0")
	if r = d.Last(); !r.OK || r.Error != "" || r.FinishedAt == nil {
		t.Fatalf("sucesso %+v", r)
	}
	// sem resultado depois de muito tempo (servidor reiniciou no meio): não trava o painel para sempre
	_ = os.Remove(filepath.Join(dir, "estado", "resultado"))
	put("inicio", strconv.FormatInt(time.Now().Add(-2*time.Hour).Unix(), 10))
	if r = d.Last(); r.Running || !strings.Contains(r.Error, "interrompida") {
		t.Fatalf("interrompida %+v", r)
	}
}

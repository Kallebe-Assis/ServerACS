// Package update consulta as versões do QuasarACS nas Releases do GitHub, pede a atualização ao servidor e lê o
// andamento dela.
//
// O painel roda num container sem acesso ao Docker, de propósito: ele só grava um PEDIDO (a tag da Release) numa
// pasta. Um serviço do systemd do servidor (quasaracs-update.path) valida o pedido, baixa a Release sempre do
// repositório definido no .env e roda o mesmo install.sh update usado pela Central NQ (backup do banco antes, volta
// sozinho se a versão nova não subir).
//
// Cada push na main gera a Release build-<commit> com quasaracs-<versão>-installer.tar.gz e
// quasaracs-<versão>-image.tar.gz (a imagem Docker). Com a imagem na Release, um repositório privado só precisa de
// um token com leitura do conteúdo (Contents: read), sem permissão de pacotes.
package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/buildinfo"
)

const (
	// DefaultRepo: de onde vêm as versões (QACS_UPDATE_REPO troca).
	DefaultRepo = "Kallebe-Assis/ServerACS"
	// DefaultAPI: API do GitHub (QACS_GITHUB_API troca; usado nos testes e em GitHub Enterprise).
	DefaultAPI = "https://api.github.com"
	// noVersion na mensagem do commit: não é oferecido como versão (a Central segue a mesma regra).
	noVersion = "[sem versao]"
)

var (
	repoRe      = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)
	tagRe       = regexp.MustCompile(`^(build-[0-9a-f]{7}|v[0-9]+\.[0-9]+\.[0-9]+)$`)
	installerRe = regexp.MustCompile(`^quasaracs-([0-9]+\.[0-9]+\.[0-9]+)-installer\.tar\.gz$`)
	imageRe     = regexp.MustCompile(`^quasaracs-([0-9]+\.[0-9]+\.[0-9]+)-image\.tar\.gz$`)
	tokenRe     = regexp.MustCompile(`^[A-Za-z0-9_]{20,255}$`)
)

// ValidTag diz se a tag tem o formato das Releases do projeto.
func ValidTag(t string) bool { return tagRe.MatchString(t) }

// ValidToken confere só o formato (o GitHub usa letras, números e "_").
func ValidToken(t string) bool { return tokenRe.MatchString(t) }

type asset struct {
	Name   string `json:"name"`
	URL    string `json:"url"` // endereço na API: funciona também em repositório privado
	Size   int64  `json:"size"`
	State  string `json:"state"`
	Digest string `json:"digest"` // sha256:<hex>
}

// Release é uma versão publicada com o pacote do instalador.
type Release struct {
	Tag       string    `json:"tag"`
	Version   string    `json:"version"`
	Commit    string    `json:"commit"`
	Title     string    `json:"title"` // primeira linha da mensagem do commit
	Published time.Time `json:"published_at"`

	installer, image asset
}

// Client fala com a API do GitHub.
type Client struct {
	API, Repo, Token string
	HTTP             *http.Client
}

// NewClient valida o repositório e aplica os padrões.
func NewClient(api, repo, token string) (*Client, error) {
	if repo == "" {
		repo = DefaultRepo
	}
	if api == "" {
		api = DefaultAPI
	}
	if !repoRe.MatchString(repo) {
		return nil, fmt.Errorf("repositório inválido %q (use dono/repositório)", repo)
	}
	return &Client{API: strings.TrimRight(api, "/"), Repo: repo, Token: token, HTTP: &http.Client{Timeout: 20 * time.Second}}, nil
}

func (c *Client) get(ctx context.Context, url, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "QuasarACS/"+buildinfo.Version)
	if c.Token != "" { // o cliente HTTP não repassa o Authorization quando o GitHub redireciona para outro domínio
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	res, err := c.HTTP.Do(req)
	for i := 1; err != nil && i <= 2 && ctx.Err() == nil; i++ { // logo depois de subir, a rede do container pode demorar
		time.Sleep(time.Duration(i) * time.Second)
		res, err = c.HTTP.Do(req)
	}
	if err != nil {
		return nil, errors.New("sem acesso ao GitHub: confira a internet e o DNS do servidor")
	}
	if res.StatusCode == http.StatusOK {
		return res, nil
	}
	res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return nil, errors.New("o GitHub recusou o token (vencido ou apagado): grave outro ou remova o token")
	case res.StatusCode == http.StatusNotFound && c.Token == "":
		return nil, errors.New("repositório " + c.Repo + " não encontrado: se ele for privado, grave um token de leitura")
	case res.StatusCode == http.StatusNotFound:
		return nil, errors.New("o token não tem acesso ao repositório " + c.Repo + " (precisa de Contents: read)")
	case res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusTooManyRequests:
		if c.Token == "" {
			return nil, errors.New("o GitHub limitou as consultas deste endereço: tente de novo mais tarde ou grave um token")
		}
		return nil, errors.New("o GitHub recusou a consulta: confira a permissão do token (Contents: read)")
	}
	return nil, fmt.Errorf("o GitHub não está respondendo agora (código %d)", res.StatusCode)
}

type apiRelease struct {
	Tag       string    `json:"tag_name"`
	Draft     bool      `json:"draft"`
	Body      string    `json:"body"`
	Target    string    `json:"target_commitish"`
	Published time.Time `json:"published_at"`
	Assets    []asset   `json:"assets"`
}

func toRelease(x apiRelease) (Release, bool) {
	if x.Draft || !ValidTag(x.Tag) || strings.Contains(strings.ToLower(strings.ReplaceAll(x.Body, "ã", "a")), noVersion) {
		return Release{}, false
	}
	title, _, _ := strings.Cut(strings.TrimSpace(x.Body), "\n")
	r := Release{Tag: x.Tag, Title: strings.TrimSpace(title), Published: x.Published}
	if strings.HasPrefix(x.Tag, "build-") {
		r.Commit = strings.TrimPrefix(x.Tag, "build-")
	} else if len(x.Target) == 40 {
		r.Commit = x.Target[:7]
	}
	for _, a := range x.Assets {
		if a.State != "" && a.State != "uploaded" {
			continue
		}
		if m := installerRe.FindStringSubmatch(a.Name); m != nil {
			r.installer, r.Version = a, m[1]
		} else if imageRe.MatchString(a.Name) {
			r.image = a
		}
	}
	return r, r.installer.URL != ""
}

// Releases devolve as versões publicadas, da mais nova para a mais antiga.
func (c *Client) Releases(ctx context.Context) ([]Release, error) {
	res, err := c.get(ctx, c.API+"/repos/"+c.Repo+"/releases?per_page=30", "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var in []apiRelease
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&in); err != nil {
		return nil, errors.New("o GitHub deu uma resposta inesperada")
	}
	out := []Release{}
	for _, x := range in {
		if r, ok := toRelease(x); ok {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return Newer(out[i].Version, out[j].Version) })
	return out, nil
}

// Newer diz se a versão a (X.Y.Z) é maior que b. Versão sem esse formato ("dev") é menor que qualquer outra.
func Newer(a, b string) bool {
	x, y := nums(a), nums(b)
	if x == nil || y == nil {
		return x != nil && y == nil
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

func nums(v string) []int {
	v, _, _ = strings.Cut(v, "-") // formato antigo: 0.2.0-e48c83a
	p := strings.Split(v, ".")
	if len(p) != 3 {
		return nil
	}
	out := make([]int, 3)
	for i, s := range p {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return nil
		}
		out[i] = n
	}
	return out
}

// Fetch baixa o instalador e a imagem da Release em dir (installer.tar.gz e image.tar.gz), conferindo o tamanho e o
// sha256 informados pelo GitHub. Roda no servidor pelo comando "quasaracs fetch-release". Release sem a imagem
// anexada: só o instalador (a imagem vem do registro).
func (c *Client) Fetch(ctx context.Context, tag, dir string) (*Release, error) {
	if !ValidTag(tag) {
		return nil, errors.New("versão pedida inválida")
	}
	res, err := c.get(ctx, c.API+"/repos/"+c.Repo+"/releases/tags/"+tag, "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	var x apiRelease
	err = json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&x)
	res.Body.Close()
	if err != nil {
		return nil, errors.New("o GitHub deu uma resposta inesperada")
	}
	r, ok := toRelease(x)
	if !ok {
		return nil, errors.New("a versão " + tag + " não tem o pacote de instalação")
	}
	dl := *c
	dl.HTTP = &http.Client{Timeout: 30 * time.Minute}
	if err := dl.download(ctx, r.installer, filepath.Join(dir, "installer.tar.gz")); err != nil {
		return nil, err
	}
	if r.image.URL != "" {
		if err := dl.download(ctx, r.image, filepath.Join(dir, "image.tar.gz")); err != nil {
			return nil, err
		}
	}
	return &r, nil
}

func (c *Client) download(ctx context.Context, a asset, path string) error {
	if !strings.HasPrefix(a.URL, c.API+"/repos/") {
		return errors.New("endereço de download inesperado em " + a.Name)
	}
	res, err := c.get(ctx, a.URL, "application/octet-stream")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), res.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return errors.New("o download de " + a.Name + " foi interrompido")
	}
	if a.Size > 0 && n != a.Size {
		return fmt.Errorf("o download de %s veio incompleto (%d de %d bytes)", a.Name, n, a.Size)
	}
	if want, ok := strings.CutPrefix(a.Digest, "sha256:"); ok && !strings.EqualFold(want, hex.EncodeToString(h.Sum(nil))) {
		return errors.New("o arquivo " + a.Name + " não confere com o publicado (sha256 diferente)")
	}
	return nil
}

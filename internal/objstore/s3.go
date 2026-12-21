// Package objstore é um cliente S3 mínimo (assinatura AWS SigV4, endereçamento por caminho) para enviar os backups
// do banco a AWS S3, Backblaze B2, Cloudflare R2, Wasabi ou MinIO. Só PUT, LIST, DELETE e HEAD de bucket.
package objstore

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

// Client fala com um bucket.
type Client struct {
	Endpoint  string // https://s3.amazonaws.com, https://<conta>.r2.cloudflarestorage.com, http://minio:9000
	Region    string // us-east-1 se vazio; R2 usa "auto"
	Bucket    string
	AccessKey string
	SecretKey string
	HTTP      *http.Client
}

// Object é um item da listagem.
type Object struct {
	Key          string    `json:"key"`
	Size         int64     `json:"size"`
	LastModified time.Time `json:"last_modified"`
}

func (c *Client) validate() error {
	if c.Endpoint == "" || c.Bucket == "" || c.AccessKey == "" || c.SecretKey == "" {
		return errors.New("armazenamento S3 incompleto (endereço, bucket, chave de acesso e segredo)")
	}
	u, err := url.Parse(c.Endpoint)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("endereço do S3 inválido (use https://…)")
	}
	return nil
}

func (c *Client) region() string {
	if c.Region == "" {
		return "us-east-1"
	}
	return c.Region
}

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Minute}
}

// uriEncode codifica como o SigV4 pede (RFC 3986; "/" mantida no caminho).
func uriEncode(s string, keepSlash bool) string {
	var b strings.Builder
	for _, ch := range []byte(s) {
		switch {
		case ch >= 'A' && ch <= 'Z', ch >= 'a' && ch <= 'z', ch >= '0' && ch <= '9', ch == '-', ch == '_', ch == '.', ch == '~':
			b.WriteByte(ch)
		case ch == '/' && keepSlash:
			b.WriteByte(ch)
		default:
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return b.String()
}

func hmacSHA(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

// request monta e assina um pedido. key "" = o bucket; payloadHash "UNSIGNED-PAYLOAD" para corpo grande.
func (c *Client) request(ctx context.Context, method, key string, query url.Values, body io.Reader, size int64, payloadHash string, now time.Time) (*http.Request, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	base, _ := url.Parse(strings.TrimRight(c.Endpoint, "/"))
	path := base.Path + "/" + c.Bucket
	if key != "" {
		path += "/" + key
	}
	canonPath := uriEncode(path, true)
	// query canônica: chaves e valores codificados, em ordem
	keys := make([]string, 0, len(query))
	for k := range query {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var qs []string
	for _, k := range keys {
		for _, v := range query[k] {
			qs = append(qs, uriEncode(k, false)+"="+uriEncode(v, false))
		}
	}
	canonQuery := strings.Join(qs, "&")
	u := base.Scheme + "://" + base.Host + canonPath
	if canonQuery != "" {
		u += "?" + canonQuery
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = size
	}
	req.Header.Set("x-amz-date", now.UTC().Format("20060102T150405Z"))
	req.Header.Set("x-amz-content-sha256", payloadHash)
	req.Header.Set("Authorization", c.Sign(method, base.Host, canonPath, canonQuery, payloadHash, now))
	return req, nil
}

// Sign calcula o cabeçalho Authorization (SigV4) assinando host, x-amz-content-sha256 e x-amz-date.
func (c *Client) Sign(method, host, canonPath, canonQuery, payloadHash string, now time.Time) string {
	amzDate := now.UTC().Format("20060102T150405Z")
	day := amzDate[:8]
	signed := "host;x-amz-content-sha256;x-amz-date"
	canonHeaders := "host:" + host + "\nx-amz-content-sha256:" + payloadHash + "\nx-amz-date:" + amzDate + "\n"
	canon := strings.Join([]string{method, canonPath, canonQuery, canonHeaders, signed, payloadHash}, "\n")
	scope := day + "/" + c.region() + "/s3/aws4_request"
	ch := sha256.Sum256([]byte(canon))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(ch[:])
	k := hmacSHA([]byte("AWS4"+c.SecretKey), day)
	k = hmacSHA(k, c.region())
	k = hmacSHA(k, "s3")
	k = hmacSHA(k, "aws4_request")
	return "AWS4-HMAC-SHA256 Credential=" + c.AccessKey + "/" + scope + ", SignedHeaders=" + signed + ", Signature=" + hex.EncodeToString(hmacSHA(k, toSign))
}

func (c *Client) do(req *http.Request, okCodes ...int) (*http.Response, error) {
	res, err := c.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("S3 inacessível: %w", err)
	}
	for _, code := range okCodes {
		if res.StatusCode == code {
			return res, nil
		}
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 8<<10))
	var e struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	_ = xml.Unmarshal(raw, &e)
	if e.Code == "" {
		e.Code = http.StatusText(res.StatusCode)
	}
	return nil, fmt.Errorf("S3 respondeu %d %s %s", res.StatusCode, e.Code, strings.TrimSpace(e.Message))
}

var emptyHash = func() string { h := sha256.Sum256(nil); return hex.EncodeToString(h[:]) }()

// Put envia um objeto pequeno (assinado com o hash do corpo).
func (c *Client) Put(ctx context.Context, key string, data []byte) error {
	h := sha256.Sum256(data)
	req, err := c.request(ctx, http.MethodPut, key, nil, strings.NewReader(string(data)), int64(len(data)), hex.EncodeToString(h[:]), time.Now())
	if err != nil {
		return err
	}
	res, err := c.do(req, 200)
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

// PutFile envia um arquivo (até 5 GB, limite do PUT simples) sem ler tudo na memória.
func (c *Client) PutFile(ctx context.Context, key, path string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if fi.Size() > 5<<30 {
		return 0, errors.New("arquivo maior que 5 GB: use «Sem o histórico de métricas» no backup")
	}
	req, err := c.request(ctx, http.MethodPut, key, nil, f, fi.Size(), "UNSIGNED-PAYLOAD", time.Now())
	if err != nil {
		return 0, err
	}
	res, err := c.do(req, 200)
	if err != nil {
		return 0, err
	}
	res.Body.Close()
	return fi.Size(), nil
}

// Delete apaga um objeto.
func (c *Client) Delete(ctx context.Context, key string) error {
	req, err := c.request(ctx, http.MethodDelete, key, nil, nil, 0, emptyHash, time.Now())
	if err != nil {
		return err
	}
	res, err := c.do(req, 200, 204)
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

// List lista os objetos com o prefixo (todas as páginas, até 10 mil).
func (c *Client) List(ctx context.Context, prefix string) ([]Object, error) {
	var out []Object
	token := ""
	for len(out) < 10000 {
		q := url.Values{"list-type": {"2"}, "prefix": {prefix}}
		if token != "" {
			q.Set("continuation-token", token)
		}
		req, err := c.request(ctx, http.MethodGet, "", q, nil, 0, emptyHash, time.Now())
		if err != nil {
			return nil, err
		}
		res, err := c.do(req, 200)
		if err != nil {
			return nil, err
		}
		var lr struct {
			Contents []struct {
				Key          string    `xml:"Key"`
				Size         int64     `xml:"Size"`
				LastModified time.Time `xml:"LastModified"`
			} `xml:"Contents"`
			IsTruncated bool   `xml:"IsTruncated"`
			NextToken   string `xml:"NextContinuationToken"`
		}
		err = xml.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&lr)
		res.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("listagem do S3 ilegível: %w", err)
		}
		for _, o := range lr.Contents {
			out = append(out, Object{Key: o.Key, Size: o.Size, LastModified: o.LastModified})
		}
		if !lr.IsTruncated || lr.NextToken == "" {
			break
		}
		token = lr.NextToken
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastModified.After(out[j].LastModified) })
	return out, nil
}

// Prune apaga os objetos do prefixo mais velhos que keep, mantendo sempre os 3 mais novos.
func (c *Client) Prune(ctx context.Context, prefix string, keep time.Duration) (int, error) {
	objs, err := c.List(ctx, prefix)
	if err != nil {
		return 0, err
	}
	n := 0
	for i, o := range objs {
		if i < 3 || time.Since(o.LastModified) < keep {
			continue
		}
		if err := c.Delete(ctx, o.Key); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// Test grava, lista e apaga um objeto pequeno (botão «Testar»).
func (c *Client) Test(ctx context.Context, prefix string) error {
	key := prefix + ".quasaracs-teste"
	if err := c.Put(ctx, key, []byte("teste do QuasarACS "+time.Now().UTC().Format(time.RFC3339))); err != nil {
		return fmt.Errorf("gravar: %w", err)
	}
	if _, err := c.List(ctx, prefix); err != nil {
		return fmt.Errorf("listar: %w", err)
	}
	if err := c.Delete(ctx, key); err != nil {
		return fmt.Errorf("apagar: %w", err)
	}
	return nil
}

// CreateBucket cria o bucket (se já existe e é seu, não é erro).
func (c *Client) CreateBucket(ctx context.Context) error {
	req, err := c.request(ctx, http.MethodPut, "", nil, nil, 0, emptyHash, time.Now())
	if err != nil {
		return err
	}
	res, err := c.do(req, 200, 409)
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

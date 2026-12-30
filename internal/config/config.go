// Package config lê a configuração do ambiente (arquivo .env do Docker Compose em /opt/quasaracs/.env).
package config

import (
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
)

// Config de um processo do QuasarACS. O mesmo binário roda três papéis (QACS_ROLE): cwmp, api e worker
// (ou "all", para desenvolvimento e instalações pequenas).
type Config struct {
	Role        string // all | cwmp | api | worker
	DatabaseURL string // QACS_DATABASE_URL
	RedisURL    string // QACS_REDIS_URL (redis://:senha@redis:6379/0)
	DataDir     string // QACS_DATA_DIR (install-id, license-state.json)
	PanelAddr   string // QACS_PANEL_ADDR (padrão :8090)
	CWMPAddr    string // QACS_CWMP_ADDR (padrão :7547)
	// CWMPTLSAddr/Cert/Key: HTTPS opcional na porta CWMP (TLS 1.2+). Vazio = só HTTP.
	CWMPTLSAddr string
	CWMPTLSCert string
	CWMPTLSKey  string
	// Redes de onde as CPEs podem falar com a porta CWMP (padrão 100.64.0.0/10 + redes privadas).
	CPENetworks []netip.Prefix
	// Atrás de proxy reverso (só painel): confiar em X-Forwarded-For destes endereços.
	TrustedProxies []netip.Prefix
	SessionSecret  string // QACS_SESSION_SECRET (≥ 32)
	DataKey        string // QACS_DATA_KEY (≥ 32): cifra das senhas de CPE no banco
	Workers        int    // QACS_WORKERS: goroutines consumidoras no papel worker (padrão 4)
	Tier           int    // QACS_TIER: CPEs previstas (escolhe limites; padrão 2000)
	UpdateDir      string // QACS_UPDATE_DIR: pasta trocada com o servidor na atualização pelo painel (vazio = sem o recurso)
	UpdateRepo     string // QACS_UPDATE_REPO: dono/repositório das versões
	GitHubAPI      string // QACS_GITHUB_API
	MaxSessions    int    // QACS_CWMP_MAX_SESSIONS: pedidos simultâneos na porta CWMP (padrão pela faixa)

	nets     atomic.Pointer[[]netip.Prefix] // redes das CPEs vindas do painel (Configurações)
	recovery atomic.Pointer[[]netip.Prefix] // rede de recuperação (roteador resetado, sem senha)
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(k))); err == nil && n > 0 {
		return n
	}
	return def
}

// DefaultCPENetworks: CGNAT (RFC 6598) e as faixas privadas, que é de onde as CPEs falam com o ACS na rede do provedor.
const DefaultCPENetworks = "100.64.0.0/10,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"

// ParsePrefixes lê uma lista separada por vírgula/espaço ("100.64.0.0/10, 10.0.0.0/8"). IP sozinho vira /32 ou /128.
func ParsePrefixes(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == ';' || r == '\n' }) {
		if !strings.Contains(f, "/") {
			a, err := netip.ParseAddr(f)
			if err != nil {
				return nil, fmt.Errorf("rede inválida %q", f)
			}
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(f)
		if err != nil {
			return nil, fmt.Errorf("rede inválida %q", f)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// Load lê o ambiente.
func Load() (*Config, error) {
	c := &Config{
		Role:          strings.ToLower(env("QACS_ROLE", "all")),
		DatabaseURL:   env("QACS_DATABASE_URL", ""),
		RedisURL:      env("QACS_REDIS_URL", "redis://localhost:6379/0"),
		DataDir:       env("QACS_DATA_DIR", "/var/lib/quasaracs"),
		PanelAddr:     env("QACS_PANEL_ADDR", ":8090"),
		CWMPAddr:      env("QACS_CWMP_ADDR", ":7547"),
		CWMPTLSAddr:   env("QACS_CWMP_TLS_ADDR", ""),
		CWMPTLSCert:   env("QACS_CWMP_TLS_CERT", ""),
		CWMPTLSKey:    env("QACS_CWMP_TLS_KEY", ""),
		SessionSecret: env("QACS_SESSION_SECRET", ""),
		DataKey:       env("QACS_DATA_KEY", ""),
		Workers:       envInt("QACS_WORKERS", 4),
		Tier:          envInt("QACS_TIER", 2000),
		MaxSessions:   envInt("QACS_CWMP_MAX_SESSIONS", 0),
		UpdateDir:     env("QACS_UPDATE_DIR", ""),
		UpdateRepo:    env("QACS_UPDATE_REPO", "Kallebe-Assis/ServerACS"),
		GitHubAPI:     env("QACS_GITHUB_API", ""),
	}
	switch c.Role {
	case "all", "cwmp", "api", "worker":
	default:
		return nil, fmt.Errorf("QACS_ROLE inválido %q (use all, cwmp, api ou worker)", c.Role)
	}
	if c.MaxSessions <= 0 {
		c.MaxSessions = DefaultMaxSessions(c.Tier)
	}
	if c.DatabaseURL == "" {
		return nil, fmt.Errorf("QACS_DATABASE_URL não definido")
	}
	var err error
	if c.CPENetworks, err = ParsePrefixes(env("QACS_CPE_NETWORKS", DefaultCPENetworks)); err != nil {
		return nil, fmt.Errorf("QACS_CPE_NETWORKS: %w", err)
	}
	if c.TrustedProxies, err = ParsePrefixes(env("QACS_TRUSTED_PROXIES", "")); err != nil {
		return nil, fmt.Errorf("QACS_TRUSTED_PROXIES: %w", err)
	}
	if (c.Role == "all" || c.Role == "api") && len(c.SessionSecret) < 32 {
		return nil, fmt.Errorf("QACS_SESSION_SECRET precisa de pelo menos 32 caracteres")
	}
	if len(c.DataKey) < 32 {
		return nil, fmt.Errorf("QACS_DATA_KEY precisa de pelo menos 32 caracteres")
	}
	if (c.CWMPTLSAddr != "") != (c.CWMPTLSCert != "" && c.CWMPTLSKey != "") {
		return nil, fmt.Errorf("HTTPS da porta CWMP: defina QACS_CWMP_TLS_ADDR, QACS_CWMP_TLS_CERT e QACS_CWMP_TLS_KEY juntos")
	}
	return c, nil
}

// Runs diz se este processo executa o papel pedido.
func (c *Config) Runs(role string) bool { return c.Role == "all" || c.Role == role }

// Networks: redes das CPEs em vigor (as do painel, em Configurações, ou QACS_CPE_NETWORKS se não houver).
func (c *Config) Networks() []netip.Prefix {
	if p := c.nets.Load(); p != nil && len(*p) > 0 {
		return *p
	}
	return c.CPENetworks
}

// SetNetworks troca as redes em vigor (lista vazia volta para QACS_CPE_NETWORKS).
func (c *Config) SetNetworks(n []netip.Prefix) { c.nets.Store(&n) }

// Recovery: a rede de recuperação (vazia = desligada).
func (c *Config) Recovery() []netip.Prefix {
	if p := c.recovery.Load(); p != nil {
		return *p
	}
	return nil
}

// SetRecovery troca a rede de recuperação.
func (c *Config) SetRecovery(n []netip.Prefix) { c.recovery.Store(&n) }

// InRecovery diz se o endereço é da rede de recuperação.
func (c *Config) InRecovery(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range c.Recovery() {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// DefaultMaxSessions: pedidos simultâneos na porta CWMP por processo, pela faixa (acima disso, 503 + Retry-After).
func DefaultMaxSessions(tier int) int {
	switch {
	case tier <= 2000:
		return 300
	case tier <= 10000:
		return 800
	case tier <= 25000:
		return 1500
	default:
		return 2000
	}
}

package api

// Tela Configurações (roteiro §15.10): rede (redes das CPEs, IPs permitidos no painel, HTTPS) e retenção.
// Backup e NetQuasar ficam em backup.go e netquasar.go.

import (
	"context"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/config"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

// panelAllow guarda a lista de IPs permitidos no painel (relida a cada 30 s ou ao salvar).
type panelAllow struct {
	mu   sync.Mutex
	nets []netip.Prefix
	at   time.Time
}

func (s *Server) panelNets(ctx context.Context) []netip.Prefix {
	s.allow.mu.Lock()
	defer s.allow.mu.Unlock()
	if time.Since(s.allow.at) > 30*time.Second {
		s.allow.nets, _ = config.ParsePrefixes(s.St.Get(ctx, store.KeyPanelAllowedIPs, ""))
		s.allow.at = time.Now()
	}
	return s.allow.nets
}

func (s *Server) forgetPanelNets() {
	s.allow.mu.Lock()
	s.allow.at = time.Time{}
	s.allow.mu.Unlock()
}

func ipAllowed(ip string, nets []netip.Prefix) bool {
	if len(nets) == 0 {
		return true
	}
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap()
	if a.IsLoopback() {
		return true // o próprio servidor (healthcheck, comando quasaracs)
	}
	for _, p := range nets {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// panelGate: com lista de IPs permitidos, o painel (API e interface) só responde a quem está nela. A integração com
// o NetQuasar tem autenticação própria e passa direto.
func (s *Server) panelGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// a rede de recuperação não alcança nada do painel, nem a tela de entrada
		if a, err := netip.ParseAddrPort(r.RemoteAddr); err == nil && s.Cfg.InRecovery(a.Addr()) {
			panic(http.ErrAbortHandler)
		}
		if a, err := netip.ParseAddr(s.clientIP(r)); err == nil && s.Cfg.InRecovery(a) {
			panic(http.ErrAbortHandler)
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/integrations/netquasar/") || r.URL.Path == "/api/v1/health" || r.URL.Path == "/api/health" {
			next.ServeHTTP(w, r)
			return
		}
		if !ipAllowed(s.clientIP(r), s.panelNets(r.Context())) {
			fail(w, http.StatusForbidden, "ip_not_allowed", "Este endereço não pode abrir o painel (Configurações → Rede → IPs permitidos).")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func prefixesString(ps []netip.Prefix) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.String())
	}
	return out
}

func (s *Server) getSystemSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	panelHTTPS := r.TLS != nil || (len(s.Cfg.TrustedProxies) > 0 && r.Header.Get("X-Forwarded-Proto") == "https" &&
		s.clientIP(r) != strings.Split(r.RemoteAddr, ":")[0])
	var cpes int64
	_ = s.St.DB.QueryRow(ctx, `SELECT count(*) FROM cpes`).Scan(&cpes)
	interval := s.St.GetInt(ctx, store.KeyInformInterval, store.DefaultInterval(s.Cfg.Tier))
	ret := map[string]int{
		"metrics": s.St.Retention(ctx, store.KeyRetMetrics), "events": s.St.Retention(ctx, store.KeyRetEvents),
		"hosts": s.St.Retention(ctx, store.KeyRetHosts), "audit": s.St.Retention(ctx, store.KeyRetAudit),
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"cpe_networks":          s.St.Get(ctx, store.KeyCPENetworks, ""),
		"cpe_networks_env":      prefixesString(s.Cfg.CPENetworks),
		"cpe_networks_active":   prefixesString(s.Cfg.Networks()),
		"panel_allowed_ips":     s.St.Get(ctx, store.KeyPanelAllowedIPs, ""),
		"your_ip":               s.clientIP(r),
		"retention":             ret,
		"retention_limits":      []int{store.MinRetention, store.MaxRetention},
		"cpes":                  cpes,
		"inform_interval_s":     interval,
		"metrics_bytes_per_day": cpes * int64(86400/max(interval, 60)) * 160,
		"https": map[string]any{
			"panel":         panelHTTPS,
			"cwmp_tls":      s.Cfg.CWMPTLSAddr != "",
			"cwmp_tls_addr": s.Cfg.CWMPTLSAddr,
			"cwmp_addr":     s.Cfg.CWMPAddr,
		},
		"max_sessions": s.Cfg.MaxSessions,
		"tier":         s.Cfg.Tier,
	})
}

func (s *Server) putSystemSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CPENetworks     *string        `json:"cpe_networks"`
		PanelAllowedIPs *string        `json:"panel_allowed_ips"`
		Retention       map[string]int `json:"retention"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	ctx := r.Context()
	if in.CPENetworks != nil {
		v := strings.TrimSpace(*in.CPENetworks)
		nets, err := config.ParsePrefixes(v)
		if err != nil {
			fail(w, 400, "bad_request", "Redes das CPEs: "+err.Error()+".")
			return
		}
		for _, p := range nets {
			if p.Bits() == 0 {
				fail(w, 400, "bad_request", "Redes das CPEs: "+p.String()+" liberaria a internet inteira; use as redes do provedor.")
				return
			}
		}
		must(s.St.Set(ctx, store.KeyCPENetworks, strings.Join(prefixesString(nets), ", ")))
		s.St.LoadNetworks(ctx, s.Cfg)
	}
	if in.PanelAllowedIPs != nil {
		v := strings.TrimSpace(*in.PanelAllowedIPs)
		nets, err := config.ParsePrefixes(v)
		if err != nil {
			fail(w, 400, "bad_request", "IPs permitidos: "+err.Error()+".")
			return
		}
		if !ipAllowed(s.clientIP(r), nets) {
			fail(w, 400, "lockout", "Seu endereço ("+s.clientIP(r)+") ficaria de fora e você perderia o acesso. Inclua-o na lista.")
			return
		}
		must(s.St.Set(ctx, store.KeyPanelAllowedIPs, strings.Join(prefixesString(nets), ", ")))
		s.forgetPanelNets()
	}
	keys := map[string]string{"metrics": store.KeyRetMetrics, "events": store.KeyRetEvents, "hosts": store.KeyRetHosts, "audit": store.KeyRetAudit}
	for k, v := range in.Retention {
		key, ok := keys[k]
		if !ok {
			continue
		}
		if v < store.MinRetention || v > store.MaxRetention {
			fail(w, 400, "bad_request", "Retenção entre "+strconv.Itoa(store.MinRetention)+" e "+strconv.Itoa(store.MaxRetention)+" dias.")
			return
		}
		must(s.St.Set(ctx, key, strconv.Itoa(v)))
	}
	s.audit(r, "settings.system", nil, in, "success", "")
	s.getSystemSettings(w, r)
}

package store

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/config"
)

// Configurações da tela Configurações (roteiro §15.10).
const (
	KeyCPENetworks     = "cpe_networks"      // redes das CPEs (vazio = QACS_CPE_NETWORKS)
	KeyPanelAllowedIPs = "panel_allowed_ips" // redes que podem abrir o painel (vazio = todas)

	KeyRetMetrics = "retention_metrics_days"
	KeyRetEvents  = "retention_events_days" // eventos, tarefas e alertas fechados
	KeyRetHosts   = "retention_hosts_days"
	KeyRetAudit   = "retention_audit_days"

	// Backup do banco em armazenamento S3 (AWS, Backblaze B2, Cloudflare R2, MinIO, Wasabi…)
	KeyS3Endpoint     = "s3_endpoint" // https://s3.us-east-005.backblazeb2.com
	KeyS3Region       = "s3_region"
	KeyS3Bucket       = "s3_bucket"
	KeyS3Prefix       = "s3_prefix"
	KeyS3AccessKey    = "s3_access_key"
	KeyS3Secret       = "s3_secret" // cifrada
	KeyS3KeepDays     = "s3_keep_days"
	KeyS3Enabled      = "s3_enabled"
	KeyS3Last         = "s3_last"             // JSON do último envio (estado, não configuração)
	KeyBackupNoMetric = "backup_skip_metrics" // "1" = pg_dump sem os dados de cpe_metrics

	// Integração com o NetQuasar
	KeyNQWebhookURL   = "nq_webhook_url"    // para onde vão os alertas (vazio = desligado)
	KeyNQSecret       = "nq_secret"         // cifrada; assina os webhooks e as consultas do NetQuasar
	KeyNQPanelURL     = "nq_panel_url"      // endereço do NetQuasar (links na tela da CPE)
	KeyNQEvents       = "nq_webhook_events" // tipos de alerta enviados (vazio = todos)
	KeyPanelPublicURL = "panel_public_url"  // endereço do painel do ACS visto pelo NetQuasar (links)

	// Atualização pelo painel: token de leitura do repositório (só se ele for privado); cifrada
	KeyUpdateToken = "update_token"

	DefaultRetention = 30
	MinRetention     = 7
	MaxRetention     = 90
)

// Retention lê um prazo de retenção (dias), dentro de 7 a 90.
func (s *Store) Retention(ctx context.Context, key string) int {
	n := s.GetInt(ctx, key, DefaultRetention)
	if n < MinRetention || n > MaxRetention {
		return DefaultRetention
	}
	return n
}

// LoadNetworks aplica em cfg as redes das CPEs gravadas no painel.
func (s *Store) LoadNetworks(ctx context.Context, cfg *config.Config) {
	rec, err := s.Read(ctx, KeyRecoveryNetworks)
	if err != nil {
		return // banco fora: continuam valendo as que já estavam
	}
	v, err := s.Read(ctx, KeyCPENetworks)
	if err != nil {
		return
	}
	if nets, err := config.ParsePrefixes(rec); err != nil {
		log.Printf("configurações: rede de recuperação inválida no banco (%v); a anterior continua valendo", err)
	} else {
		cfg.SetRecovery(nets)
	}
	if v == "" {
		cfg.SetNetworks(nil)
		return
	}
	nets, err := config.ParsePrefixes(v)
	if err != nil {
		log.Printf("configurações: redes das CPEs inválidas no banco (%v); usando QACS_CPE_NETWORKS", err)
		cfg.SetNetworks(nil)
		return
	}
	cfg.SetNetworks(nets)
}

// WatchNetworks relê as redes das CPEs a cada 30 s (todos os papéis: a porta CWMP filtra por elas e o painel e o
// worker só fazem Connection Request para dentro delas).
func (s *Store) WatchNetworks(ctx context.Context, cfg *config.Config) {
	s.LoadNetworks(ctx, cfg)
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.LoadNetworks(ctx, cfg)
		}
	}
}

// PPPoEBase: login em minúsculas sem @domínio (chave do assinante).
func PPPoEBase(u string) string {
	u = strings.ToLower(strings.TrimSpace(u))
	if i := strings.IndexByte(u, '@'); i > 0 {
		u = u[:i]
	}
	return u
}

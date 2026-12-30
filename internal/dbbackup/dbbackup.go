// Package dbbackup envia o backup diário do banco (pg_dump feito no servidor pelo comando quasaracs) para um
// armazenamento S3 e apaga os antigos (padrão 30 dias). O host roda:
//
//	quasaracs backup diario
//	  → pg_dump (sem os dados de cpe_metrics se «backup_skip_metrics»)
//	  → docker compose exec -T api quasaracs backup-upload NOME < arquivo
package dbbackup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/objstore"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

// DefaultKeepDays: quanto tempo os backups ficam no S3.
const DefaultKeepDays = 30

// Settings é a configuração do destino (tela Configurações → Backup).
type Settings struct {
	Enabled     bool   `json:"enabled"`
	Endpoint    string `json:"endpoint"`
	Region      string `json:"region"`
	Bucket      string `json:"bucket"`
	Prefix      string `json:"prefix"`
	AccessKey   string `json:"access_key"`
	HasSecret   bool   `json:"has_secret"`
	KeepDays    int    `json:"keep_days"`
	SkipMetrics bool   `json:"skip_metrics"`
}

// Last é o resultado do último envio.
type Last struct {
	At     time.Time `json:"at"`
	OK     bool      `json:"ok"`
	Error  string    `json:"error,omitempty"`
	Key    string    `json:"key,omitempty"`
	Size   int64     `json:"size,omitempty"`
	Pruned int       `json:"pruned,omitempty"`
}

// Load lê a configuração.
func Load(ctx context.Context, st *store.Store) Settings {
	s := Settings{
		Enabled:     st.Get(ctx, store.KeyS3Enabled, "0") == "1",
		Endpoint:    st.Get(ctx, store.KeyS3Endpoint, ""),
		Region:      st.Get(ctx, store.KeyS3Region, ""),
		Bucket:      st.Get(ctx, store.KeyS3Bucket, ""),
		Prefix:      st.Get(ctx, store.KeyS3Prefix, "quasaracs/"),
		AccessKey:   st.Get(ctx, store.KeyS3AccessKey, ""),
		HasSecret:   st.GetSecret(ctx, store.KeyS3Secret) != "",
		KeepDays:    st.GetInt(ctx, store.KeyS3KeepDays, DefaultKeepDays),
		SkipMetrics: st.Get(ctx, store.KeyBackupNoMetric, "0") == "1",
	}
	if s.KeepDays < 1 {
		s.KeepDays = DefaultKeepDays
	}
	return s
}

// Client monta o cliente S3 com o segredo guardado.
func Client(ctx context.Context, st *store.Store, s Settings) *objstore.Client {
	return &objstore.Client{Endpoint: s.Endpoint, Region: s.Region, Bucket: s.Bucket, AccessKey: s.AccessKey,
		SecretKey: st.GetSecret(ctx, store.KeyS3Secret)}
}

// LastResult lê o resultado do último envio.
func LastResult(ctx context.Context, st *store.Store) *Last {
	var l Last
	if json.Unmarshal([]byte(st.Get(ctx, store.KeyS3Last, "")), &l) != nil || l.At.IsZero() {
		return nil
	}
	return &l
}

// ErrDisabled: envio para S3 desligado (não é erro: o backup local continua).
var ErrDisabled = errors.New("envio para S3 desligado (Configurações → Backup)")

var nameRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,120}$`)

// Upload envia o arquivo (lido de r) com o nome dado, apaga os antigos e grava o resultado.
func Upload(ctx context.Context, st *store.Store, name string, r io.Reader) (*Last, error) {
	s := Load(ctx, st)
	if !s.Enabled {
		return nil, ErrDisabled
	}
	last := &Last{At: time.Now().UTC()}
	err := func() error {
		if !nameRe.MatchString(name) {
			return errors.New("nome de arquivo inválido")
		}
		tmp, err := os.CreateTemp("", "qacs-backup-*.dump")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		if _, err := io.Copy(tmp, r); err != nil {
			tmp.Close()
			return fmt.Errorf("ler o arquivo: %w", err)
		}
		if err := tmp.Close(); err != nil {
			return err
		}
		c := Client(ctx, st, s)
		last.Key = path.Join(strings.Trim(s.Prefix, "/"), name)
		if last.Size, err = c.PutFile(ctx, last.Key, tmp.Name()); err != nil {
			return err
		}
		pfx := strings.Trim(s.Prefix, "/")
		if pfx != "" {
			pfx += "/"
		}
		last.Pruned, err = c.Prune(ctx, pfx, time.Duration(s.KeepDays)*24*time.Hour)
		if err != nil {
			return fmt.Errorf("enviado, mas apagar os antigos falhou: %w", err)
		}
		return nil
	}()
	last.OK = err == nil
	if err != nil {
		last.Error = err.Error()
	}
	b, _ := json.Marshal(last)
	_ = st.Set(ctx, store.KeyS3Last, string(b))
	st.Audit(ctx, "system", "backup diário", "", "backup.s3_upload", nil,
		map[string]string{"key": last.Key, "size": strconv.FormatInt(last.Size, 10)}, map[bool]string{true: "success", false: "error"}[last.OK], last.Error)
	return last, err
}

// PgDumpArgs: argumentos extras do pg_dump conforme a configuração (o comando do host pergunta antes de rodar).
func PgDumpArgs(ctx context.Context, st *store.Store) string {
	// os arquivos de firmware nunca entram: são grandes e podem ser enviados de novo
	args := "--exclude-table-data=public.firmware_chunks"
	if st.Get(ctx, store.KeyBackupNoMetric, "0") == "1" {
		args += " --exclude-table-data=public.cpe_metrics*"
	}
	return args
}

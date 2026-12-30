// Package cfgbackup gera, envia para a Central NQ e importa o backup de configuração do QuasarACS
// (contrato da Central, 01-contrato-central.md §12.4.1).
//
// O arquivo (JSON) leva só configuração, nunca histórico de CPEs:
//
//	{"_schema":{"kind":"quasaracs_configuration","version":1,"exported_at":"…","app_version":"…"},
//	 "sections":{"settings":{"rows":[{"key","value"}]},       configurações comuns
//	             "secrets":{"rows":[{"key","value"}]},        senha do ACS, S3, NetQuasar (em claro: o arquivo
//	                                                          vai cifrado para a Central; baixado, guarde com cuidado)
//	             "alert_rules":{"rows":[…]},
//	             "drivers":{"rows":[{"definition"}]},         drivers enviados pelo provedor
//	             "subscribers":{"rows":[…]},                  assinantes cadastrados à mão / NetQuasar / ERP
//	             "roles":{"rows":[…]}, "users":{"rows":[…]}}} usuários com o hash da senha (sem 2FA)
//
// Importação: nada é apagado; o que está no arquivo é criado ou atualizado. Segredos e usuários só com a opção.
package cfgbackup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Kallebe-Assis/ServerACS/internal/drivers"
	"github.com/Kallebe-Assis/ServerACS/internal/license"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

const (
	Kind          = "quasaracs_configuration"
	SchemaVersion = 1
	statusFile    = "central-config-backup.json"
)

// SecretKeys: configurações cifradas que vão na seção "secrets".
var SecretKeys = []string{store.KeyACSPass, store.KeyS3Secret, store.KeyNQSecret}

// skipKeys: estado interno, não configuração.
var skipKeys = map[string]bool{store.KeySetupDone: true, store.KeyDiskGuard: true, store.KeyS3Last: true,
	store.KeyUpdateToken: true} // token do GitHub: é deste servidor, não vai no backup

// State é o que vai no check-in da Central ("config_backup") e aparece na tela Backup.
type State struct {
	LastTryAt *time.Time `json:"last_try_at,omitempty"`
	LastOKAt  *time.Time `json:"last_ok_at,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

type bundle struct {
	Schema struct {
		Kind    string `json:"kind"`
		Version int    `json:"version"`
	} `json:"_schema"`
	Sections map[string]struct {
		Rows []json.RawMessage `json:"rows"`
	} `json:"sections"`
}

// Export monta o JSON do backup.
func Export(ctx context.Context, st *store.Store, appVersion string) ([]byte, time.Time, error) {
	now := time.Now().UTC()
	secretSQL := `SELECT key, '' AS value FROM settings WHERE false`
	queries := []struct{ name, sql string }{
		{"settings", `SELECT key, value FROM settings WHERE value_enc IS NULL ORDER BY key`},
		{"secrets", secretSQL},
		{"alert_rules", `SELECT type, enabled, threshold, window_min FROM alert_rules ORDER BY type`},
		{"drivers", `SELECT definition FROM device_drivers WHERE source='upload' ORDER BY slug`},
		{"subscribers", `SELECT pppoe_base, name, code, source, notes FROM subscribers WHERE source <> 'pppoe_auto' ORDER BY pppoe_base`},
		{"blocks", `SELECT serial, reason, created_by FROM cpe_blocks ORDER BY serial`},
		{"roles", `SELECT name, builtin, permissions, require_2fa FROM roles ORDER BY id`},
		{"users", `SELECT u.name, u.email, u.password_hash, r.name AS role, u.active FROM users u JOIN roles r ON r.id=u.role_id ORDER BY u.id`},
	}
	sections := map[string]any{}
	for _, q := range queries {
		if q.name == "secrets" {
			rows := []map[string]string{}
			for _, k := range SecretKeys {
				if v := st.GetSecret(ctx, k); v != "" {
					rows = append(rows, map[string]string{"key": k, "value": v})
				}
			}
			sections["secrets"] = map[string]any{"rows": rows}
			continue
		}
		var rows json.RawMessage
		if err := st.DB.QueryRow(ctx, `SELECT COALESCE(json_agg(t), '[]'::json) FROM (`+q.sql+`) t`).Scan(&rows); err != nil {
			return nil, now, fmt.Errorf("%s: %w", q.name, err)
		}
		if q.name == "settings" {
			rows = dropSkipped(rows)
		}
		sections[q.name] = map[string]any{"rows": rows}
	}
	out := map[string]any{
		"_schema":  map[string]any{"kind": Kind, "version": SchemaVersion, "exported_at": now.Format(time.RFC3339), "app_version": appVersion},
		"sections": sections,
	}
	b, err := json.Marshal(out)
	return b, now, err
}

func dropSkipped(raw json.RawMessage) json.RawMessage {
	var rows []map[string]any
	if json.Unmarshal(raw, &rows) != nil {
		return raw
	}
	out := rows[:0]
	for _, r := range rows {
		if k, _ := r["key"].(string); !skipKeys[k] {
			out = append(out, r)
		}
	}
	b, _ := json.Marshal(out)
	return b
}

// ImportOptions: o que restaurar além de configurações, regras, drivers e assinantes.
type ImportOptions struct {
	Secrets bool `json:"secrets"` // senha do ACS, S3, NetQuasar
	Users   bool `json:"users"`   // perfis e usuários (a senha volta a ser a do backup; 2FA precisa ser ligado de novo)
}

// ImportResult resume o que foi feito.
type ImportResult struct {
	Settings    int      `json:"settings"`
	Secrets     int      `json:"secrets"`
	AlertRules  int      `json:"alert_rules"`
	Drivers     int      `json:"drivers"`
	Subscribers int      `json:"subscribers"`
	Blocks      int      `json:"blocks"`
	Roles       int      `json:"roles"`
	Users       int      `json:"users"`
	Skipped     []string `json:"skipped"`
}

// Import restaura um backup. Nada é apagado.
func Import(ctx context.Context, st *store.Store, raw []byte, opt ImportOptions) (*ImportResult, error) {
	var b bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, errors.New("arquivo não é um JSON válido")
	}
	if b.Schema.Kind != Kind {
		if strings.HasSuffix(b.Schema.Kind, "_configuration") {
			return nil, fmt.Errorf("este arquivo é backup de outro sistema (%s), não do QuasarACS", b.Schema.Kind)
		}
		return nil, errors.New("arquivo não é um backup de configuração do QuasarACS")
	}
	if b.Schema.Version > SchemaVersion {
		return nil, fmt.Errorf("backup de uma versão mais nova do QuasarACS (formato %d): atualize antes de importar", b.Schema.Version)
	}
	res := &ImportResult{Skipped: []string{}}
	tx, err := st.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	skip := func(what string, err error) {
		if len(res.Skipped) < 200 {
			res.Skipped = append(res.Skipped, what+": "+err.Error())
		}
	}
	// cada linha num savepoint: uma linha com problema não derruba o resto
	each := func(section string, fn func(sp pgx.Tx, row json.RawMessage) (string, error)) {
		for _, row := range b.Sections[section].Rows {
			sp, err := tx.Begin(ctx)
			if err != nil {
				skip(section, err)
				continue
			}
			if what, err := fn(sp, row); err != nil {
				_ = sp.Rollback(ctx)
				skip(what, err)
			} else {
				_ = sp.Commit(ctx)
			}
		}
	}
	type kv struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}

	each("settings", func(sp pgx.Tx, row json.RawMessage) (string, error) {
		var r kv
		if err := json.Unmarshal(row, &r); err != nil {
			return "configuração", err
		}
		if r.Key == "" || skipKeys[r.Key] || isSecret(r.Key) {
			return "configuração " + r.Key, errors.New("chave ignorada")
		}
		if r.Key == store.KeyPanelAllowedIPs && r.Value != "" {
			return "IPs permitidos no painel", errors.New("não restaurado, para não trancar o painel; confira em Configurações → Rede")
		}
		if r.Key == store.KeyRecoveryNetworks && r.Value != "" {
			return "rede de recuperação", errors.New("não religada: ela aceita roteador sem senha; ligue em Recuperação → Rede")
		}
		_, err := sp.Exec(ctx, `INSERT INTO settings(key,value,updated_at) VALUES($1,$2,now())
			ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, value_enc=NULL, updated_at=now()`, r.Key, r.Value)
		if err == nil {
			res.Settings++
		}
		return "configuração " + r.Key, err
	})

	if opt.Secrets {
		each("secrets", func(sp pgx.Tx, row json.RawMessage) (string, error) {
			var r kv
			if err := json.Unmarshal(row, &r); err != nil {
				return "segredo", err
			}
			if !isSecret(r.Key) || r.Value == "" {
				return "segredo " + r.Key, errors.New("chave ignorada")
			}
			_, err := sp.Exec(ctx, `INSERT INTO settings(key,value,value_enc,updated_at) VALUES($1,'',$2,now())
				ON CONFLICT (key) DO UPDATE SET value_enc=EXCLUDED.value_enc, updated_at=now()`, r.Key, st.Box.SealString(r.Value))
			if err == nil {
				res.Secrets++
			}
			return "segredo " + r.Key, err
		})
	}

	each("alert_rules", func(sp pgx.Tx, row json.RawMessage) (string, error) {
		var r struct {
			Type      string  `json:"type"`
			Enabled   bool    `json:"enabled"`
			Threshold float64 `json:"threshold"`
			WindowMin int     `json:"window_min"`
		}
		if err := json.Unmarshal(row, &r); err != nil {
			return "regra de alerta", err
		}
		tag, err := sp.Exec(ctx, `UPDATE alert_rules SET enabled=$2, threshold=$3, window_min=$4, updated_at=now() WHERE type=$1`,
			r.Type, r.Enabled, r.Threshold, r.WindowMin)
		if err == nil && tag.RowsAffected() == 0 {
			err = errors.New("tipo de alerta desconhecido")
		}
		if err == nil {
			res.AlertRules++
		}
		return "regra " + r.Type, err
	})

	each("drivers", func(sp pgx.Tx, row json.RawMessage) (string, error) {
		var r struct {
			Definition json.RawMessage `json:"definition"`
		}
		if err := json.Unmarshal(row, &r); err != nil {
			return "driver", err
		}
		d, err := drivers.Parse(r.Definition)
		if err != nil {
			return "driver", err
		}
		if d.Status == "generic" {
			d.Status = "community"
		}
		_, err = sp.Exec(ctx, `INSERT INTO device_drivers(slug,manufacturer,product_class,firmware,data_model,priority,status,definition,version,source)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,'upload')
			ON CONFLICT (slug) DO UPDATE SET manufacturer=EXCLUDED.manufacturer, product_class=EXCLUDED.product_class, firmware=EXCLUDED.firmware,
				data_model=EXCLUDED.data_model, priority=EXCLUDED.priority, status=EXCLUDED.status, definition=EXCLUDED.definition,
				version=EXCLUDED.version, updated_at=now()`,
			d.Slug, d.Manufacturer, d.ProductClass, d.Firmware, d.DataModel, d.Priority, d.Status, []byte(r.Definition), d.Version)
		if err == nil {
			res.Drivers++
		}
		return "driver " + d.Slug, err
	})

	each("subscribers", func(sp pgx.Tx, row json.RawMessage) (string, error) {
		var r struct {
			PPPoEBase string `json:"pppoe_base"`
			Name      string `json:"name"`
			Code      string `json:"code"`
			Source    string `json:"source"`
			Notes     string `json:"notes"`
		}
		if err := json.Unmarshal(row, &r); err != nil {
			return "assinante", err
		}
		if strings.TrimSpace(r.PPPoEBase) == "" {
			return "assinante", errors.New("sem login PPPoE")
		}
		_, err := sp.Exec(ctx, `INSERT INTO subscribers(pppoe_base,name,code,source,notes) VALUES($1,$2,$3,$4,$5)
			ON CONFLICT (pppoe_base) DO UPDATE SET name=EXCLUDED.name, code=EXCLUDED.code, source=EXCLUDED.source,
				notes=EXCLUDED.notes, updated_at=now()`, strings.ToLower(r.PPPoEBase), r.Name, r.Code, r.Source, r.Notes)
		if err == nil {
			res.Subscribers++
		}
		return "assinante " + r.PPPoEBase, err
	})

	each("blocks", func(sp pgx.Tx, row json.RawMessage) (string, error) {
		var r struct {
			Serial string `json:"serial"`
			Reason string `json:"reason"`
			By     string `json:"created_by"`
		}
		if err := json.Unmarshal(row, &r); err != nil {
			return "bloqueio", err
		}
		if r.Serial == "" {
			return "bloqueio", errors.New("sem serial")
		}
		_, err := sp.Exec(ctx, `INSERT INTO cpe_blocks(serial,reason,created_by) VALUES(upper($1),$2,$3) ON CONFLICT (serial) DO NOTHING`, r.Serial, r.Reason, r.By)
		if err == nil {
			res.Blocks++
		}
		return "bloqueio " + r.Serial, err
	})

	if opt.Users {
		each("roles", func(sp pgx.Tx, row json.RawMessage) (string, error) {
			var r struct {
				Name        string   `json:"name"`
				Builtin     string   `json:"builtin"`
				Permissions []string `json:"permissions"`
				Require2FA  bool     `json:"require_2fa"`
			}
			if err := json.Unmarshal(row, &r); err != nil {
				return "perfil", err
			}
			if r.Name == "" {
				return "perfil", errors.New("sem nome")
			}
			if r.Permissions == nil {
				r.Permissions = []string{}
			}
			var err error
			if r.Builtin != "" { // perfis de fábrica: só a exigência de 2FA é do provedor
				_, err = sp.Exec(ctx, `UPDATE roles SET require_2fa=$2 WHERE builtin=$1`, r.Builtin, r.Require2FA)
			} else {
				_, err = sp.Exec(ctx, `INSERT INTO roles(name,permissions,require_2fa) VALUES($1,$2,$3)
					ON CONFLICT (name) DO UPDATE SET permissions=EXCLUDED.permissions, require_2fa=EXCLUDED.require_2fa`,
					r.Name, r.Permissions, r.Require2FA)
			}
			if err == nil {
				res.Roles++
			}
			return "perfil " + r.Name, err
		})
		each("users", func(sp pgx.Tx, row json.RawMessage) (string, error) {
			var u struct {
				Name         string `json:"name"`
				Email        string `json:"email"`
				PasswordHash string `json:"password_hash"`
				Role         string `json:"role"`
				Active       bool   `json:"active"`
			}
			if err := json.Unmarshal(row, &u); err != nil {
				return "usuário", err
			}
			what := "usuário " + u.Email
			if u.Email == "" || u.PasswordHash == "" {
				return what, errors.New("dados incompletos")
			}
			var roleID int64
			if err := sp.QueryRow(ctx, `SELECT id FROM roles WHERE name=$1`, u.Role).Scan(&roleID); err != nil {
				return what, errors.New("perfil " + u.Role + " não existe")
			}
			tag, err := sp.Exec(ctx, `UPDATE users SET name=$2, password_hash=$3, role_id=$4, active=$5, updated_at=now() WHERE lower(email)=lower($1)`,
				u.Email, u.Name, u.PasswordHash, roleID, u.Active)
			if err == nil && tag.RowsAffected() == 0 {
				_, err = sp.Exec(ctx, `INSERT INTO users(name,email,password_hash,role_id,active) VALUES($1,$2,$3,$4,$5)`,
					u.Name, u.Email, u.PasswordHash, roleID, u.Active)
			}
			if err == nil {
				res.Users++
			}
			return what, err
		})
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return res, nil
}

func isSecret(k string) bool {
	for _, s := range SecretKeys {
		if s == k {
			return true
		}
	}
	return false
}

// Runner envia o backup para a Central: diário e quando ela pede.
type Runner struct {
	St      *store.Store
	License *license.Manager
	Version string
	DataDir string

	mu    sync.Mutex
	st    State
	busy  sync.Mutex
	reqCh chan string
}

func NewRunner(st *store.Store, lic *license.Manager, version, dataDir string) *Runner {
	r := &Runner{St: st, License: lic, Version: version, DataDir: dataDir, reqCh: make(chan string, 1)}
	if b, err := os.ReadFile(filepath.Join(dataDir, statusFile)); err == nil {
		_ = json.Unmarshal(b, &r.st)
	}
	return r
}

// State devolve o estado do último envio.
func (r *Runner) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st
}

// Request agenda um envio (pedido da Central); não bloqueia.
func (r *Runner) Request() {
	select {
	case r.reqCh <- "requested":
	default:
	}
}

// Run confere a cada hora se passaram 24 h do último envio aceito e atende na hora os pedidos da Central.
func (r *Runner) Run(ctx context.Context) {
	if !r.License.Ready() {
		return
	}
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	first := time.After(3 * time.Minute)
	for {
		reason := ""
		select {
		case <-ctx.Done():
			return
		case reason = <-r.reqCh:
		case <-first:
		case <-tick.C:
		}
		if reason == "" {
			st := r.State()
			if st.LastOKAt != nil && time.Since(*st.LastOKAt) < 24*time.Hour {
				continue
			}
			reason = "daily"
		}
		c, cancel := context.WithTimeout(ctx, 5*time.Minute)
		if err := r.Send(c, reason); err != nil {
			log.Printf("backup de configuração: envio para a Central falhou: %v", err)
		} else {
			log.Printf("backup de configuração: enviado para a Central (%s)", reason)
		}
		cancel()
		if reason == "requested" { // a Central fica sabendo do resultado no check-in seguinte
			cc, cancel := context.WithTimeout(ctx, 30*time.Second)
			r.License.CheckNow(cc)
			cancel()
		}
	}
}

// Send gera e envia agora (reason: daily | requested | manual).
func (r *Runner) Send(ctx context.Context, reason string) error {
	if !r.busy.TryLock() {
		return errors.New("já há um envio do backup em andamento")
	}
	defer r.busy.Unlock()
	now := time.Now().UTC()
	raw, at, err := Export(ctx, r.St, r.Version)
	if err == nil {
		err = r.License.UploadConfigBackup(ctx, raw, reason, at)
	}
	r.mu.Lock()
	r.st.LastTryAt = &now
	if err != nil {
		r.st.LastError = err.Error()
	} else {
		r.st.LastError = ""
		ok := time.Now().UTC()
		r.st.LastOKAt = &ok
	}
	b, _ := json.Marshal(r.st)
	r.mu.Unlock()
	_ = os.MkdirAll(r.DataDir, 0o750)
	_ = os.WriteFile(filepath.Join(r.DataDir, statusFile), b, 0o600)
	return err
}

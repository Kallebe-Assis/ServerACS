// Package store reúne o acesso ao PostgreSQL usado por mais de um papel (configurações, CPEs, tarefas).
package store

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Kallebe-Assis/ServerACS/internal/secret"
)

// Store guarda o pool e a caixa de cifra.
type Store struct {
	DB  *pgxpool.Pool
	Box *secret.Box
}

// Chaves de configuração (tabela settings).
const (
	KeyACSUser          = "acs_username"
	KeyACSPass          = "acs_password" // cifrada
	KeyAllowBasic       = "cwmp_allow_basic"
	KeyInformInterval   = "inform_interval_s"
	KeySignalCritical   = "signal_critical_dbm"
	KeySignalWarning    = "signal_warning_dbm"
	KeyACSPublicURL     = "acs_public_url"
	KeyConnReqEnabled   = "conn_req_enabled"
	KeySetupDone        = "setup_done"
	KeyDiskGuard        = "disk_guard" // "1" = histórico de métricas pausado por falta de disco
	DefaultSignalCrit   = -27.0
	DefaultSignalWarn   = -25.0
	DefaultConnReqUserP = "qacs-"
)

// Get lê uma configuração (def se não existe).
func (s *Store) Get(ctx context.Context, key, def string) string {
	var v string
	if err := s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key=$1`, key).Scan(&v); err != nil {
		return def
	}
	return v
}

// Read lê uma configuração e diz se o banco falhou ("" = não existe).
func (s *Store) Read(ctx context.Context, key string) (string, error) {
	var v string
	err := s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key=$1`, key).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// GetInt / GetFloat: atalhos.
func (s *Store) GetInt(ctx context.Context, key string, def int) int {
	if n, err := strconv.Atoi(s.Get(ctx, key, "")); err == nil {
		return n
	}
	return def
}

func (s *Store) GetFloat(ctx context.Context, key string, def float64) float64 {
	if n, err := strconv.ParseFloat(s.Get(ctx, key, ""), 64); err == nil {
		return n
	}
	return def
}

// Set grava uma configuração.
func (s *Store) Set(ctx context.Context, key, value string) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO settings(key,value,updated_at) VALUES($1,$2,now())
		ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_at=now()`, key, value)
	return err
}

// GetSecret lê uma configuração cifrada.
func (s *Store) GetSecret(ctx context.Context, key string) string {
	var b []byte
	if err := s.DB.QueryRow(ctx, `SELECT value_enc FROM settings WHERE key=$1`, key).Scan(&b); err != nil || len(b) == 0 {
		return ""
	}
	v, err := s.Box.OpenString(b)
	if err != nil {
		return ""
	}
	return v
}

// SetSecret grava uma configuração cifrada.
func (s *Store) SetSecret(ctx context.Context, key, value string) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO settings(key,value,value_enc,updated_at) VALUES($1,'',$2,now())
		ON CONFLICT (key) DO UPDATE SET value_enc=EXCLUDED.value_enc, updated_at=now()`, key, s.Box.SealString(value))
	return err
}

// DefaultInterval: intervalo de informe pela faixa de CPEs (roteiro §10.2) quando não configurado.
func DefaultInterval(tier int) int {
	switch {
	case tier <= 2000:
		return 300
	case tier <= 10000:
		return 600
	default:
		return 900
	}
}

// CPEPlan é o que a porta CWMP precisa saber da CPE para montar a sessão.
type CPEPlan struct {
	ID              string
	ConnReqState    string
	ConnReqUser     string
	IntervalState   string
	DesiredInterval int
	DriverSlug      string
}

// Plan lê o estado da CPE (found=false se é a primeira vez).
func (s *Store) Plan(ctx context.Context, oui, serial string) (CPEPlan, bool, error) {
	var p CPEPlan
	err := s.DB.QueryRow(ctx, `SELECT id::text, conn_req_state, conn_req_user, interval_state, desired_interval_s, driver_slug
		FROM cpes WHERE oui=$1 AND serial_number=$2`, oui, serial).
		Scan(&p.ID, &p.ConnReqState, &p.ConnReqUser, &p.IntervalState, &p.DesiredInterval, &p.DriverSlug)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, false, nil
	}
	return p, err == nil, err
}

// Task é uma ação pedida no painel para uma CPE.
type Task struct {
	ID     int64           `json:"id"`
	CPEID  string          `json:"cpe_id"`
	Type   string          `json:"type"` // sync | reboot | ping | traceroute | wifi | pppoe | firmware | factory_reset
	Params json.RawMessage `json:"params,omitempty"`
	Status string          `json:"status"`
	Result json.RawMessage `json:"result,omitempty"`
}

const taskCols = `id, cpe_id::text, type, COALESCE(params,'{}'::jsonb), status, COALESCE(result,'{}'::jsonb)`

// OpenTasks devolve as tarefas na fila (não vencidas) da CPE, mais antigas primeiro. As de uma recuperação só saem
// pela rede de recuperação, para o endereço que foi liberado.
func (s *Store) OpenTasks(ctx context.Context, cpeID string) ([]Task, error) {
	return s.tasks(ctx, `SELECT `+taskCols+` FROM cpe_tasks
		WHERE cpe_id=$1 AND status='queued' AND expires_at > now() AND NOT COALESCE(params ? 'recovery', false) ORDER BY id LIMIT 5`, cpeID)
}

// WaitingTasks devolve as que a CPE já recebeu e que terminam quando ela volta (login PPPoE, firmware).
func (s *Store) WaitingTasks(ctx context.Context, cpeID string) ([]Task, error) {
	return s.tasks(ctx, `SELECT `+taskCols+` FROM cpe_tasks
		WHERE cpe_id=$1 AND status='running' AND type IN ('pppoe','firmware') AND expires_at > now() ORDER BY id`, cpeID)
}

// RunningTask devolve uma ação em andamento da CPE (nil se já terminou ou é de outra).
func (s *Store) RunningTask(ctx context.Context, cpeID string, id int64) (*Task, error) {
	ts, err := s.tasks(ctx, `SELECT `+taskCols+` FROM cpe_tasks WHERE cpe_id=$1 AND id=$2 AND status='running'`, cpeID, id)
	if err != nil || len(ts) == 0 {
		return nil, err
	}
	return &ts[0], nil
}

// TaskSecret lê o conteúdo cifrado da ação.
func (s *Store) TaskSecret(ctx context.Context, id int64) (b []byte, err error) {
	err = s.DB.QueryRow(ctx, `SELECT secret_enc FROM cpe_tasks WHERE id=$1`, id).Scan(&b)
	return
}

// TaskFirmware: o arquivo que uma ação em andamento manda baixar (nil se ela não está mais em andamento).
func (s *Store) TaskFirmware(ctx context.Context, id int64) (*Firmware, error) {
	var fid int64
	err := s.DB.QueryRow(ctx, `SELECT (params->>'firmware_id')::bigint FROM cpe_tasks
		WHERE id=$1 AND type='firmware' AND status IN ('queued','running') AND expires_at > now()`, id).Scan(&fid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.GetFirmware(ctx, fid)
}

func (s *Store) tasks(ctx context.Context, q string, args ...any) ([]Task, error) {
	rows, err := s.DB.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		var t Task
		if err := rows.Scan(&t.ID, &t.CPEID, &t.Type, &t.Params, &t.Status, &t.Result); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RunningDiagnostic devolve o diagnóstico (ping/traceroute) que está esperando o "8 DIAGNOSTICS COMPLETE".
func (s *Store) RunningDiagnostic(ctx context.Context, cpeID string) (*Task, error) {
	var t Task
	err := s.DB.QueryRow(ctx, `SELECT id, cpe_id::text, type, COALESCE(params,'{}'::jsonb), status FROM cpe_tasks
		WHERE cpe_id=$1 AND status='running' AND type IN ('ping','traceroute') AND expires_at > now() ORDER BY id DESC LIMIT 1`, cpeID).
		Scan(&t.ID, &t.CPEID, &t.Type, &t.Params, &t.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &t, err
}

// SetTask muda o estado de uma tarefa aberta (running, done, failed). Terminada ou cancelada, ela não muda mais.
func (s *Store) SetTask(ctx context.Context, id int64, status string, result any, errCode string) error {
	var res []byte
	if result != nil {
		res, _ = json.Marshal(result)
	}
	_, err := s.DB.Exec(ctx, `UPDATE cpe_tasks SET status=$2, result=COALESCE($3::jsonb, result), error_code=$4,
		finished_at = CASE WHEN $2 IN ('done','failed','expired') THEN now() ELSE finished_at END,
		secret_enc = CASE WHEN $2 IN ('done','failed','expired') THEN NULL ELSE secret_enc END,
		expires_at = CASE WHEN $2='running' THEN GREATEST(expires_at, now() + interval '10 minutes') ELSE expires_at END
		WHERE id=$1 AND status IN ('queued','running')`, id, status, res, errCode)
	return err
}

// Audit grava uma linha de auditoria.
func (s *Store) Audit(ctx context.Context, actorType, actorName, ip, action string, cpeID *string, newValue any, status, detail string) {
	var nv []byte
	if newValue != nil {
		nv, _ = json.Marshal(newValue)
	}
	_, _ = s.DB.Exec(ctx, `INSERT INTO audit_logs(actor_type,actor_name,ip,action,cpe_id,new_value,status,error_detail)
		VALUES($1,$2,$3,$4,$5::uuid,$6,$7,$8)`, actorType, actorName, ip, action, cpeID, nv, status, detail)
}

// Now: relógio do banco (para testes que comparam).
func (s *Store) Now(ctx context.Context) time.Time {
	var t time.Time
	_ = s.DB.QueryRow(ctx, `SELECT now()`).Scan(&t)
	return t
}

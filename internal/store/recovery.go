package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
)

const (
	KeyRecoveryNetworks = "recovery_networks" // faixa da rede de recuperação (vazio = desligada)

	// ReleaseTTL: por quanto tempo uma liberação vale.
	ReleaseTTL = "30 minutes"

	recoveryPerIP = 3   // seriais novos por endereço, por hora
	recoveryMax   = 500 // pedidos guardados ao mesmo tempo
)

// ErrRecoveryFull: um endereço inventando seriais, ou pedidos demais. A chamada é ignorada.
var ErrRecoveryFull = errors.New("limite de pedidos de recuperação")

// Recovery é o pedido de um roteador na rede de recuperação.
type Recovery struct {
	ID       int64
	Released bool // liberado por alguém, no prazo e neste endereço
	Tasks    []int64
}

// SeeRecovery registra a chamada. Não cria CPE nem ação: isso é da liberação.
func (s *Store) SeeRecovery(ctx context.Context, d cwmp.DeviceID, sw, ip string) (*Recovery, error) {
	cut := func(v string) string {
		v = strings.ToValidUTF8(strings.ReplaceAll(v, "\x00", ""), "")
		if r := []rune(v); len(r) > 80 {
			v = string(r[:80])
		}
		return v
	}
	d.OUI, d.Manufacturer, d.ProductClass, sw = cut(d.OUI), cut(d.Manufacturer), cut(d.ProductClass), cut(sw)
	x := &Recovery{}
	// liberado e chamando de outro endereço: o pedido fica com o endereço que foi liberado, e o outro só é anotado
	err := s.DB.QueryRow(ctx, `UPDATE recovery_requests r SET
			other_ip = CASE WHEN ip <> $3::inet AND (n.held OR last_seen_at > now() - interval '30 minutes') THEN CASE WHEN n.held THEN $3::inet ELSE ip END ELSE other_ip END,
			other_ip_at = CASE WHEN ip <> $3::inet AND (n.held OR last_seen_at > now() - interval '30 minutes') THEN now() ELSE other_ip_at END,
			ip = CASE WHEN n.held THEN ip ELSE $3::inet END,
			first_seen_at = CASE WHEN last_seen_at < now() - interval '30 minutes' THEN now() ELSE first_seen_at END,
			last_seen_at = CASE WHEN n.held AND ip <> $3::inet THEN last_seen_at ELSE now() END,
			informs = informs + 1, manufacturer=$4, product_class=$5, software_version=$6
		FROM (SELECT id, COALESCE(released_until > now(), false) AS held FROM recovery_requests WHERE oui=$1 AND upper(serial)=upper($2) FOR UPDATE) n
		WHERE r.id = n.id
		RETURNING r.id, n.held AND r.released_ip = $3::inet, r.tasks`, d.OUI, d.SerialNumber, ip, d.Manufacturer, d.ProductClass, sw).Scan(&x.ID, &x.Released, &x.Tasks)
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return x, err
	}
	err = s.DB.QueryRow(ctx, `INSERT INTO recovery_requests(oui,serial,manufacturer,product_class,software_version,ip,informs)
		SELECT $1,$2,$3,$4,$5,$6::inet,1
		WHERE (SELECT count(*) FROM recovery_requests WHERE ip=$6::inet AND first_seen_at > now() - interval '1 hour') < $7
			AND (SELECT count(*) FROM recovery_requests WHERE last_seen_at > now() - interval '1 hour') < $8
		ON CONFLICT DO NOTHING RETURNING id`, d.OUI, d.SerialNumber, d.Manufacturer, d.ProductClass, sw, ip, recoveryPerIP, recoveryMax).Scan(&x.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrRecoveryFull
	}
	return x, err
}

// RecoveryNote guarda um aviso sobre a recuperação (o que o roteador não aceitou).
func (s *Store) RecoveryNote(ctx context.Context, id int64, note string) {
	_, _ = s.DB.Exec(ctx, `UPDATE recovery_requests SET note=$2 WHERE id=$1`, id, note)
}

// RecoveryTasks devolve as ações da liberação que ainda valem.
func (s *Store) RecoveryTasks(ctx context.Context, ids []int64) ([]Task, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return s.tasks(ctx, `SELECT `+taskCols+` FROM cpe_tasks WHERE id = ANY($1) AND status IN ('queued','running') AND expires_at > now() ORDER BY id`, ids)
}

// StillReleased diz se a liberação continua de pé para este endereço.
func (s *Store) StillReleased(ctx context.Context, id int64, ip string) (ok bool, err error) {
	err = s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM recovery_requests WHERE id=$1 AND released_ip=$2::inet AND released_until > now())`, id, ip).Scan(&ok)
	return
}

// Blocked diz se o serial está bloqueado e conta a tentativa.
func (s *Store) Blocked(ctx context.Context, serial, ip string) (bool, error) {
	var hits int64
	err := s.DB.QueryRow(ctx, `UPDATE cpe_blocks SET hits=hits+1, last_ip=$2::inet, last_seen_at=now() WHERE serial=upper($1) RETURNING hits`, serial, ip).Scan(&hits)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// BlockedSerials lê todos os seriais bloqueados.
func (s *Store) BlockedSerials(ctx context.Context) (map[string]bool, error) {
	rows, err := s.DB.Query(ctx, `SELECT serial FROM cpe_blocks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out[v] = true
	}
	return out, rows.Err()
}

// Block bloqueia um serial, encerra a liberação e cancela o que esperava por ele (apagando as senhas).
func (s *Store) Block(ctx context.Context, serial, reason, by string) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO cpe_blocks(serial,reason,created_by) VALUES(upper($1),$2,$3) ON CONFLICT (serial) DO UPDATE SET reason=EXCLUDED.reason, created_by=EXCLUDED.created_by, created_at=now()`, []any{serial, reason, by}},
		{`UPDATE recovery_requests SET released_until=NULL, released_ip=NULL WHERE upper(serial)=upper($1)`, []any{serial}},
		{`UPDATE cpe_tasks SET status='failed', finished_at=now(), secret_enc=NULL, error_code='blocked', result=jsonb_build_object('message','Cancelada: o roteador foi bloqueado.')
			WHERE status IN ('queued','running') AND cpe_id IN (SELECT id FROM cpes WHERE upper(serial_number)=upper($1))`, []any{serial}},
	} {
		if _, err := tx.Exec(ctx, q.sql, q.args...); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// Release é o que alguém autorizou gravar num roteador.
type Release struct {
	RequestID int64
	IP, By    string
	Config    Provision
}

// ErrMoved: o pedido mudou entre a tela e a liberação (outro endereço, sumiu ou foi bloqueado).
var ErrMoved = errors.New("o pedido mudou")

// ReleaseRecovery autoriza um pedido: cria a CPE se ela nunca informou, troca as ações abertas pelas da liberação e
// abre o prazo, só para aquele endereço. Devolve a CPE.
func (s *Store) ReleaseRecovery(ctx context.Context, in Release) (string, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var oui, serial, man, class string
	err = tx.QueryRow(ctx, `SELECT oui, serial, manufacturer, product_class FROM recovery_requests r WHERE id=$1 AND ip=$2::inet
		AND NOT EXISTS (SELECT 1 FROM cpe_blocks b WHERE b.serial=upper(r.serial)) FOR UPDATE`, in.RequestID, in.IP).Scan(&oui, &serial, &man, &class)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrMoved
	}
	if err != nil {
		return "", err
	}
	var cpe string
	// resetado: as credenciais de chamada e o intervalo que o ACS gravou nele se perderam
	if err := tx.QueryRow(ctx, `INSERT INTO cpes(oui,serial_number,manufacturer,product_class,status) VALUES($1,$2,$3,$4,'offline')
		ON CONFLICT (oui,serial_number) DO UPDATE SET conn_req_state='', interval_state='' RETURNING id::text`, oui, serial, man, class).Scan(&cpe); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE cpe_tasks SET status='failed', finished_at=now(), secret_enc=NULL, error_code='replaced',
		result=jsonb_build_object('message','Trocada pela configuração da recuperação.') WHERE cpe_id=$1 AND type IN ('wifi','pppoe') AND status IN ('queued','running')`, cpe); err != nil {
		return "", err
	}
	var ids []int64
	add := func(typ string, params map[string]any, secret []byte) error {
		params["recovery"] = in.RequestID
		var id int64
		err := tx.QueryRow(ctx, `INSERT INTO cpe_tasks(cpe_id,type,params,secret_enc,requested_by,expires_at) VALUES($1,$2,$3,$4,$5, now() + $6::interval) RETURNING id`,
			cpe, typ, params, secret, in.By, ReleaseTTL).Scan(&id)
		ids = append(ids, id)
		return err
	}
	if w := in.Config.WiFi(); w != nil {
		if err := add("wifi", map[string]any{"networks": PublicWiFi(w)}, s.Seal(WiFiTask{Networks: w})); err != nil {
			return "", err
		}
	}
	if err := add("pppoe", PublicPPPoE(in.Config.Login()), s.Seal(PPPoETask{PPPoEChange: in.Config.Login()})); err != nil { // por último: ele sai desta rede
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE recovery_requests SET released_by=$2, released_until=now() + $3::interval, released_ip=ip, tasks=$4, note='' WHERE id=$1`,
		in.RequestID, in.By, ReleaseTTL, ids); err != nil {
		return "", err
	}
	return cpe, tx.Commit(ctx)
}

// CancelRelease volta atrás numa liberação. Devolve false se o roteador já recebeu o login.
func (s *Store) CancelRelease(ctx context.Context, id int64) (bool, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var tasks []int64
	if err := tx.QueryRow(ctx, `SELECT tasks FROM recovery_requests WHERE id=$1 FOR UPDATE`, id).Scan(&tasks); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrMoved
		}
		return false, err
	}
	tag, err := tx.Exec(ctx, `UPDATE cpe_tasks SET status='failed', finished_at=now(), secret_enc=NULL, error_code='cancelled',
		result=jsonb_build_object('message','Liberação cancelada.') WHERE id = ANY($1) AND status='queued'`, tasks)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE recovery_requests SET released_until=NULL, released_ip=NULL WHERE id=$1`, id); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// RecoveryStale: pppoe entregue há mais que isto e o roteador ainda aqui = ele não aplicou.
const RecoveryStale = 2 * time.Minute

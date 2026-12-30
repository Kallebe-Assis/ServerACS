package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Kallebe-Assis/ServerACS/internal/drivers"
	"github.com/Kallebe-Assis/ServerACS/internal/secret"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

// ---- drivers (roteiro §14: biblioteca, importar/exportar pacotes) ----

func (s *Server) listDrivers(w http.ResponseWriter, r *http.Request) {
	type row struct {
		Slug, Name, Status, DataModel, Manufacturer, ProductClass, Firmware, Version, Source, Notes string
		Priority                                                                                    int
		CPEs                                                                                        int64
	}
	counts := map[string]int64{}
	if rows, err := s.St.DB.Query(r.Context(), `SELECT driver_slug, count(*) FROM cpes GROUP BY 1`); err == nil {
		for rows.Next() {
			var k string
			var n int64
			if rows.Scan(&k, &n) == nil {
				counts[k] = n
			}
		}
		rows.Close()
		must(rows.Err())
	}
	out := []map[string]any{}
	for _, d := range s.Drivers.All() {
		out = append(out, map[string]any{"slug": d.Slug, "name": d.Name, "status": d.Status, "data_model": d.DataModel,
			"manufacturer": d.Manufacturer, "product_class": d.ProductClass, "firmware": d.Firmware, "version": d.Version,
			"source": d.Source, "notes": d.Notes, "priority": d.Priority, "cpes": counts[d.Slug]})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) exportDriver(w http.ResponseWriter, r *http.Request) {
	d := s.Drivers.Get(chi.URLParam(r, "slug"))
	if d == nil {
		fail(w, 404, "not_found", "Driver não encontrado.")
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+d.Slug+`.json"`)
	writeJSON(w, http.StatusOK, d)
}

// importDrivers aceita um driver (objeto) ou um pacote (lista ou {"drivers":[...]}).
func (s *Server) importDrivers(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		fail(w, 400, "bad_request", "Arquivo ilegível.")
		return
	}
	var items []json.RawMessage
	trim := strings.TrimSpace(string(raw))
	switch {
	case strings.HasPrefix(trim, "["):
		err = json.Unmarshal(raw, &items)
	case strings.Contains(trim, `"drivers"`):
		var pk struct {
			Drivers []json.RawMessage `json:"drivers"`
		}
		err = json.Unmarshal(raw, &pk)
		items = pk.Drivers
	default:
		items = []json.RawMessage{raw}
	}
	if err != nil || len(items) == 0 || len(items) > 500 {
		fail(w, 400, "bad_request", "Envie um driver JSON ou um pacote com até 500 drivers.")
		return
	}
	var parsed []*drivers.Driver
	for i, it := range items {
		d, err := drivers.Parse(it)
		if err != nil {
			fail(w, 400, "invalid_driver", "Item "+strconv.Itoa(i+1)+": "+err.Error())
			return
		}
		if strings.HasPrefix(d.Slug, "generic-") {
			fail(w, 400, "invalid_driver", "O prefixo generic- é reservado aos drivers embutidos.")
			return
		}
		parsed = append(parsed, d)
	}
	ctx := r.Context()
	for i, d := range parsed {
		if d.Status == "generic" {
			d.Status = "community"
		}
		def := items[i]
		if _, err := s.St.DB.Exec(ctx, `INSERT INTO device_drivers(slug,manufacturer,product_class,firmware,data_model,priority,status,definition,version,source)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,'upload')
			ON CONFLICT (slug) DO UPDATE SET manufacturer=EXCLUDED.manufacturer, product_class=EXCLUDED.product_class, firmware=EXCLUDED.firmware,
				data_model=EXCLUDED.data_model, priority=EXCLUDED.priority, status=EXCLUDED.status, definition=EXCLUDED.definition,
				version=EXCLUDED.version, updated_at=now()`,
			d.Slug, d.Manufacturer, d.ProductClass, d.Firmware, d.DataModel, d.Priority, d.Status, []byte(def), d.Version); err != nil {
			logErr("importDrivers", err)
			fail(w, 500, "db", "Não consegui gravar o driver "+d.Slug+".")
			return
		}
	}
	_ = s.St.LoadDrivers(ctx, s.Drivers)
	slugs := make([]string, 0, len(parsed))
	for _, d := range parsed {
		slugs = append(slugs, d.Slug)
	}
	s.audit(r, "drivers.import", nil, slugs, "success", "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "imported": slugs})
}

func (s *Server) deleteDriver(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	tag, err := s.St.DB.Exec(r.Context(), `DELETE FROM device_drivers WHERE slug=$1 AND source='upload'`, slug)
	if err != nil || tag.RowsAffected() == 0 {
		fail(w, 404, "not_found", "Driver enviado não encontrado (os embutidos não podem ser apagados).")
		return
	}
	_ = s.St.LoadDrivers(r.Context(), s.Drivers)
	s.audit(r, "drivers.delete", nil, slug, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- configurações do ACS (o que o técnico digita na CPE para adotá-la, roteiro §2.5) ----

func (s *Server) getACSSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	writeJSON(w, http.StatusOK, map[string]any{
		"acs_public_url":      s.St.Get(ctx, store.KeyACSPublicURL, ""),
		"acs_username":        s.St.Get(ctx, store.KeyACSUser, ""),
		"acs_password":        s.St.GetSecret(ctx, store.KeyACSPass),
		"allow_basic":         s.St.Get(ctx, store.KeyAllowBasic, "0") == "1",
		"conn_req_enabled":    s.St.Get(ctx, store.KeyConnReqEnabled, "1") == "1",
		"inform_interval_s":   s.St.GetInt(ctx, store.KeyInformInterval, store.DefaultInterval(s.Cfg.Tier)),
		"signal_critical_dbm": s.St.GetFloat(ctx, store.KeySignalCritical, store.DefaultSignalCrit),
		"signal_warning_dbm":  s.St.GetFloat(ctx, store.KeySignalWarning, store.DefaultSignalWarn),
		"cwmp_port":           strings.TrimPrefix(s.Cfg.CWMPAddr[strings.LastIndex(s.Cfg.CWMPAddr, ":"):], ":"),
		"tier":                s.Cfg.Tier,
	})
}

func (s *Server) putACSSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ACSPublicURL       *string  `json:"acs_public_url"`
		ACSUsername        *string  `json:"acs_username"`
		RegeneratePassword bool     `json:"regenerate_password"`
		AllowBasic         *bool    `json:"allow_basic"`
		ConnReqEnabled     *bool    `json:"conn_req_enabled"`
		InformInterval     *int     `json:"inform_interval_s"`
		SignalCritical     *float64 `json:"signal_critical_dbm"`
		SignalWarning      *float64 `json:"signal_warning_dbm"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	ctx := r.Context()
	b2s := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	if in.InformInterval != nil && (*in.InformInterval < 60 || *in.InformInterval > 86400) {
		fail(w, 400, "bad_request", "Intervalo de informe entre 60 e 86400 segundos.")
		return
	}
	if in.ACSUsername != nil {
		u := strings.TrimSpace(*in.ACSUsername)
		if len(u) < 3 || len(u) > 64 || strings.ContainsAny(u, " :\"") {
			fail(w, 400, "bad_request", "Usuário ACS: 3 a 64 caracteres, sem espaço, aspas ou dois-pontos.")
			return
		}
		must(s.St.Set(ctx, store.KeyACSUser, u))
	}
	if in.ACSPublicURL != nil {
		must(s.St.Set(ctx, store.KeyACSPublicURL, strings.TrimSpace(*in.ACSPublicURL)))
	}
	if in.RegeneratePassword {
		must(s.St.SetSecret(ctx, store.KeyACSPass, secret.RandomString(20)))
	}
	if in.AllowBasic != nil {
		must(s.St.Set(ctx, store.KeyAllowBasic, b2s(*in.AllowBasic)))
	}
	if in.ConnReqEnabled != nil {
		must(s.St.Set(ctx, store.KeyConnReqEnabled, b2s(*in.ConnReqEnabled)))
	}
	if in.InformInterval != nil {
		must(s.St.Set(ctx, store.KeyInformInterval, strconv.Itoa(*in.InformInterval)))
		// cada CPE recebe o novo valor (com a variação de ±7%) na próxima sessão
		mustExec(s.St.DB.Exec(ctx, `UPDATE cpes SET desired_interval_s=0, interval_state='' WHERE interval_state<>'refused'`))
	}
	if in.SignalCritical != nil {
		must(s.St.Set(ctx, store.KeySignalCritical, strconv.FormatFloat(*in.SignalCritical, 'f', 1, 64)))
	}
	if in.SignalWarning != nil {
		must(s.St.Set(ctx, store.KeySignalWarning, strconv.FormatFloat(*in.SignalWarning, 'f', 1, 64)))
	}
	if s.OnACSChange != nil {
		s.OnACSChange()
	}
	s.audit(r, "settings.acs", nil, map[string]any{"interval": in.InformInterval, "regenerated_password": in.RegeneratePassword,
		"allow_basic": in.AllowBasic, "conn_req_enabled": in.ConnReqEnabled}, "success", "")
	s.getACSSettings(w, r)
}

// ---- usuários e perfis (§9) ----

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	s.jsonRows(w, r, `SELECT u.id, u.name, u.email, u.role_id, r.name AS role_name, u.active, u.totp_enabled, u.last_login_at, u.last_login_ip, u.created_at
		FROM users u JOIN roles r ON r.id=u.role_id ORDER BY u.name`)
}

func (s *Server) listRoles(w http.ResponseWriter, r *http.Request) {
	s.jsonRows(w, r, `SELECT id, name, builtin, permissions, require_2fa FROM roles ORDER BY id`)
}

type userIn struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
	RoleID   int64  `json:"role_id"`
	Active   *bool  `json:"active"`
	Reset2FA bool   `json:"reset_2fa"`
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var in userIn
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	in.Name, in.Email = strings.TrimSpace(in.Name), strings.ToLower(strings.TrimSpace(in.Email))
	if in.Name == "" || !strings.Contains(in.Email, "@") || in.RoleID == 0 {
		fail(w, 400, "bad_request", "Informe nome, e-mail e perfil.")
		return
	}
	hash, err := HashPassword(in.Password)
	if err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	var id int64
	if err := s.St.DB.QueryRow(r.Context(), `INSERT INTO users(name,email,password_hash,role_id) VALUES($1,$2,$3,$4) RETURNING id`,
		in.Name, in.Email, hash, in.RoleID).Scan(&id); err != nil {
		switch pgCode(err) {
		case "23505":
			fail(w, 409, "duplicate", "Já existe um usuário com este e-mail.")
		case "23503":
			fail(w, 400, "bad_request", "O perfil escolhido não existe mais. Recarregue a tela.")
		default:
			must(err)
		}
		return
	}
	s.audit(r, "user.create", nil, map[string]any{"id": id, "email": in.Email, "role_id": in.RoleID}, "success", "")
	writeJSON(w, http.StatusOK, map[string]int64{"id": id})
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	var in userIn
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	ctx := r.Context()
	if in.Active != nil && !*in.Active && id == userOf(r).ID {
		fail(w, 400, "bad_request", "Você não pode desativar o próprio usuário.")
		return
	}
	if in.Name != "" {
		mustExec(s.St.DB.Exec(ctx, `UPDATE users SET name=$2, updated_at=now() WHERE id=$1`, id, strings.TrimSpace(in.Name)))
	}
	if in.RoleID != 0 {
		if id == userOf(r).ID && in.RoleID != userOf(r).RoleID {
			fail(w, 400, "bad_request", "Você não pode trocar o próprio perfil.")
			return
		}
		mustExec(s.St.DB.Exec(ctx, `UPDATE users SET role_id=$2, updated_at=now() WHERE id=$1`, id, in.RoleID))
	}
	if in.Active != nil {
		mustExec(s.St.DB.Exec(ctx, `UPDATE users SET active=$2, updated_at=now() WHERE id=$1`, id, *in.Active))
		if !*in.Active {
			mustExec(s.St.DB.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, id))
		}
	}
	if in.Password != "" {
		hash, err := HashPassword(in.Password)
		if err != nil {
			fail(w, 400, "bad_request", err.Error())
			return
		}
		mustExec(s.St.DB.Exec(ctx, `UPDATE users SET password_hash=$2, updated_at=now() WHERE id=$1`, id, hash))
		mustExec(s.St.DB.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, id))
	}
	if in.Reset2FA {
		mustExec(s.St.DB.Exec(ctx, `UPDATE users SET totp_enabled=false, totp_secret_enc=NULL, updated_at=now() WHERE id=$1`, id))
	}
	in.Password = ""
	s.audit(r, "user.update", nil, map[string]any{"id": id, "role_id": in.RoleID, "active": in.Active, "reset_2fa": in.Reset2FA}, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// AllPermissions: lista fechada (a tela de perfis mostra estas caixas).
var AllPermissions = []string{"cpes.view", "cpes.sync", "cpes.diagnostics", "cpes.reboot", "cpes.link", "cpes.secrets.view", "cpes.tree",
	"cpes.delete", "cpes.wifi.write", "cpes.pppoe.write", "cpes.factory_reset", "firmware.manage", "ztp.manage", "recovery.manage", "drivers.manage", "alerts.manage", "field.use", "users.manage", "settings.manage", "backups.manage", "audit.view"}

func (s *Server) updateRole(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	var in struct {
		Permissions []string `json:"permissions"`
		Require2FA  *bool    `json:"require_2fa"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	valid := map[string]bool{}
	for _, p := range AllPermissions {
		valid[p] = true
	}
	var perms []string
	for _, p := range in.Permissions {
		if valid[p] {
			perms = append(perms, p)
		}
	}
	var builtin string
	if err := s.St.DB.QueryRow(r.Context(), `SELECT builtin FROM roles WHERE id=$1`, id).Scan(&builtin); err != nil {
		fail(w, 404, "not_found", "Perfil não encontrado.")
		return
	}
	if builtin == "admin" {
		perms = AllPermissions // o Administrador sempre tem tudo (ninguém fica trancado para fora)
	}
	if in.Permissions != nil {
		mustExec(s.St.DB.Exec(r.Context(), `UPDATE roles SET permissions=$2 WHERE id=$1`, id, perms))
	}
	if in.Require2FA != nil {
		mustExec(s.St.DB.Exec(r.Context(), `UPDATE roles SET require_2fa=$2 WHERE id=$1`, id, *in.Require2FA))
	}
	s.audit(r, "role.update", nil, map[string]any{"id": id, "permissions": perms, "require_2fa": in.Require2FA}, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	// acts: códigos das ações cujo nome na tela bate com a busca ("Mudou o Wi-Fi")
	s.jsonRows(w, r, `SELECT a.id, a.actor_type, a.actor_name, a.ip, a.action, a.cpe_id, c.serial_number, a.new_value, a.status, a.error_detail, a.created_at
		FROM audit_logs a LEFT JOIN cpes c ON c.id = a.cpe_id
		WHERE ($2 = '' OR a.actor_type = $2)
			AND ($3 = '' OR a.action = ANY($4) OR strpos(lower(a.actor_name || ' ' || a.ip || ' ' || a.action || ' ' || COALESCE(c.serial_number,'') || ' ' || COALESCE(a.new_value::text,'')), $3) > 0)
		ORDER BY a.id DESC LIMIT 100 OFFSET $1`, (page-1)*100, r.URL.Query().Get("who"), q, strings.Split(r.URL.Query().Get("acts"), ","))
}

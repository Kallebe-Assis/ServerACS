-- QuasarACS — esquema inicial (roteiro_server_ACS.md §13).

-- Configurações chave/valor (redes das CPEs, credenciais ACS, coleta, retenção, integrações).
-- value_enc: valores secretos cifrados com QACS_DATA_KEY.
CREATE TABLE settings (
	key        text PRIMARY KEY,
	value      text  NOT NULL DEFAULT '',
	value_enc  bytea,
	updated_at timestamptz NOT NULL DEFAULT now()
);

-- Usuários, perfis e permissões (§9).
CREATE TABLE roles (
	id          bigserial PRIMARY KEY,
	name        text    NOT NULL UNIQUE,
	builtin     text    NOT NULL DEFAULT '',   -- admin | engineering | support | field | readonly | '' (criado pelo provedor)
	permissions text[]  NOT NULL DEFAULT '{}',
	require_2fa boolean NOT NULL DEFAULT false,
	created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE users (
	id            bigserial PRIMARY KEY,
	name          text    NOT NULL,
	email         text    NOT NULL,
	password_hash text    NOT NULL,
	role_id       bigint  NOT NULL REFERENCES roles(id),
	active        boolean NOT NULL DEFAULT true,
	totp_secret_enc bytea,
	totp_enabled  boolean NOT NULL DEFAULT false,
	last_login_at timestamptz,
	last_login_ip text NOT NULL DEFAULT '',
	created_at    timestamptz NOT NULL DEFAULT now(),
	updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX users_email_idx ON users (lower(email));

CREATE TABLE sessions (
	token_hash text PRIMARY KEY,          -- sha256 do cookie
	user_id    bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	ip         text   NOT NULL DEFAULT '',
	user_agent text   NOT NULL DEFAULT '',
	created_at timestamptz NOT NULL DEFAULT now(),
	last_seen  timestamptz NOT NULL DEFAULT now(),
	expires_at timestamptz NOT NULL
);
CREATE INDEX sessions_user_idx ON sessions(user_id);

INSERT INTO roles(name,builtin,permissions) VALUES
 ('Administrador','admin','{cpes.view,cpes.sync,cpes.diagnostics,cpes.reboot,cpes.link,cpes.secrets.view,cpes.tree,cpes.delete,drivers.manage,alerts.manage,field.use,users.manage,settings.manage,backups.manage,audit.view}'),
 ('Engenharia (N2)','engineering','{cpes.view,cpes.sync,cpes.diagnostics,cpes.reboot,cpes.link,cpes.secrets.view,cpes.tree,cpes.delete,drivers.manage,alerts.manage,field.use,audit.view}'),
 ('Suporte (N1)','support','{cpes.view,cpes.sync,cpes.diagnostics,cpes.reboot,cpes.link,field.use}'),
 ('Técnico de campo','field','{cpes.view,cpes.sync,cpes.diagnostics,cpes.link,field.use}'),
 ('Somente leitura','readonly','{cpes.view}');

-- Auditoria (30 dias, §9.6).
CREATE TABLE audit_logs (
	id           bigserial PRIMARY KEY,
	actor_type   text NOT NULL,                 -- user | system | central | netquasar
	actor_name   text NOT NULL DEFAULT '',
	ip           text NOT NULL DEFAULT '',
	action       text NOT NULL,
	cpe_id       uuid,
	old_value    jsonb,
	new_value    jsonb,
	status       text NOT NULL DEFAULT 'success',
	error_detail text NOT NULL DEFAULT '',
	created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_logs_created_idx ON audit_logs(created_at DESC);
CREATE INDEX audit_logs_cpe_idx ON audit_logs(cpe_id, created_at DESC) WHERE cpe_id IS NOT NULL;

-- Drivers (§14). source: builtin (embutido no binário) | upload (enviado pelo provedor, tem prioridade).
CREATE TABLE device_drivers (
	id            bigserial PRIMARY KEY,
	slug          text NOT NULL UNIQUE,
	manufacturer  text NOT NULL DEFAULT '',     -- padrão (regex, sem diferenciar maiúsculas)
	product_class text NOT NULL DEFAULT '',     -- padrão (regex)
	firmware      text NOT NULL DEFAULT '',     -- padrão (regex) da versão de firmware
	data_model    text NOT NULL DEFAULT '',     -- tr098 | tr181 | '' (qualquer)
	priority      int  NOT NULL DEFAULT 0,
	status        text NOT NULL DEFAULT 'community', -- homologated | community | generic
	definition    jsonb NOT NULL,               -- mapa de parâmetros, transforms, limites
	version       text NOT NULL DEFAULT '',
	source        text NOT NULL DEFAULT 'upload',
	updated_at    timestamptz NOT NULL DEFAULT now()
);

-- Assinantes (vínculo pelo login PPPoE lido da CPE, §12).
CREATE TABLE subscribers (
	id             bigserial PRIMARY KEY,
	pppoe_base     text NOT NULL UNIQUE,         -- login em minúsculas, sem @domínio
	name           text NOT NULL DEFAULT '',
	code           text NOT NULL DEFAULT '',
	source         text NOT NULL DEFAULT 'pppoe_auto', -- pppoe_auto | manual | netquasar | erp
	notes          text NOT NULL DEFAULT '',
	current_cpe_id uuid,
	created_at     timestamptz NOT NULL DEFAULT now(),
	updated_at     timestamptz NOT NULL DEFAULT now()
);

-- CPEs: estado atual (§13.1).
CREATE TABLE cpes (
	id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
	serial_number    text NOT NULL,
	oui              text NOT NULL DEFAULT '',
	manufacturer     text NOT NULL DEFAULT '',
	product_class    text NOT NULL DEFAULT '',
	hardware_version text NOT NULL DEFAULT '',
	software_version text NOT NULL DEFAULT '',
	data_model       text NOT NULL DEFAULT '',   -- tr098 | tr181
	driver_slug      text NOT NULL DEFAULT '',
	mac_wan          text NOT NULL DEFAULT '',
	pppoe_username   text NOT NULL DEFAULT '',
	pppoe_base       text NOT NULL DEFAULT '',
	subscriber_id    bigint REFERENCES subscribers(id) ON DELETE SET NULL,
	link_source      text NOT NULL DEFAULT '',   -- pppoe_auto | manual | erp
	remote_ip        inet,                       -- IP de onde veio o último Inform
	cgnat_ip         inet,
	ipv6_prefix      text NOT NULL DEFAULT '',
	connection_request_url text NOT NULL DEFAULT '',
	conn_req_user    text NOT NULL DEFAULT '',
	conn_req_pass_enc bytea,
	conn_req_state   text NOT NULL DEFAULT '',   -- '' | set | default | refused | auth_failed
	inform_interval_s int NOT NULL DEFAULT 0,
	desired_interval_s int NOT NULL DEFAULT 0,
	interval_state   text NOT NULL DEFAULT '',   -- '' | set | refused
	rx_power         real,
	tx_power         real,
	temperature      real,
	uptime_s         bigint,
	pppoe_uptime_s   bigint,
	pppoe_status     text NOT NULL DEFAULT '',
	wifi             jsonb,                      -- por banda; senha cifrada à parte
	lan              jsonb,
	resources        jsonb,
	params           jsonb,                      -- último valor de cada chave padronizada (driver)
	last_inform_at   timestamptz,
	last_boot_at     timestamptz,
	last_events      text[] NOT NULL DEFAULT '{}',
	status           text NOT NULL DEFAULT 'online', -- online | offline | critical_signal
	first_seen_at    timestamptz NOT NULL DEFAULT now(),
	updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX cpes_serial_idx ON cpes (oui, serial_number);
CREATE INDEX cpes_pppoe_idx ON cpes (pppoe_base) WHERE pppoe_base <> '';
CREATE INDEX cpes_last_inform_idx ON cpes (last_inform_at);
CREATE INDEX cpes_subscriber_idx ON cpes (subscriber_id);

-- Eventos (boots, quedas, mudanças) — 30 dias.
CREATE TABLE cpe_events (
	id     bigserial PRIMARY KEY,
	cpe_id uuid NOT NULL REFERENCES cpes(id) ON DELETE CASCADE,
	ts     timestamptz NOT NULL DEFAULT now(),
	type   text NOT NULL,
	detail jsonb
);
CREATE INDEX cpe_events_cpe_idx ON cpe_events(cpe_id, ts DESC);
CREATE INDEX cpe_events_ts_idx ON cpe_events USING brin(ts);

-- Dispositivos conectados (estado atual + primeira/última vez visto, 30 dias).
CREATE TABLE cpe_hosts (
	cpe_id        uuid NOT NULL REFERENCES cpes(id) ON DELETE CASCADE,
	mac           text NOT NULL,
	hostname      text NOT NULL DEFAULT '',
	ip            text NOT NULL DEFAULT '',
	interface     text NOT NULL DEFAULT '',
	rssi_dbm      real,
	active        boolean NOT NULL DEFAULT true,
	first_seen_at timestamptz NOT NULL DEFAULT now(),
	last_seen_at  timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY (cpe_id, mac)
);

-- Tarefas (espelho durável da fila do Redis, §11).
CREATE TABLE cpe_tasks (
	id           bigserial PRIMARY KEY,
	cpe_id       uuid NOT NULL REFERENCES cpes(id) ON DELETE CASCADE,
	type         text NOT NULL,                  -- sync | ping | traceroute | reboot
	params       jsonb,
	status       text NOT NULL DEFAULT 'queued', -- queued | running | done | failed | expired
	result       jsonb,
	error_code   text NOT NULL DEFAULT '',
	requested_by text NOT NULL DEFAULT '',
	expires_at   timestamptz NOT NULL,
	created_at   timestamptz NOT NULL DEFAULT now(),
	finished_at  timestamptz
);
CREATE INDEX cpe_tasks_open_idx ON cpe_tasks(cpe_id) WHERE status IN ('queued','running');

-- Histórico de métricas: 30 dias com todas as leituras, uma partição por dia (§10.5, §13.3).
CREATE TABLE cpe_metrics (
	cpe_id          uuid        NOT NULL,
	ts              timestamptz NOT NULL,
	rx_power        real,
	tx_power        real,
	temperature     real,
	uptime_s        bigint,
	pppoe_up        boolean,
	wifi_clients_24 smallint,
	wifi_clients_5  smallint,
	hosts_total     smallint,
	cpu_pct         real,
	mem_pct         real,
	wan_rx_bytes    bigint,
	wan_tx_bytes    bigint
) PARTITION BY RANGE (ts);

-- Cria as partições diárias que faltam (de hoje até +2 dias) e apaga as mais velhas que keep_days.
CREATE OR REPLACE FUNCTION qacs_metrics_partitions(keep_days int) RETURNS void AS $$
DECLARE
	d date;
	r record;
BEGIN
	FOR i IN 0..2 LOOP
		d := current_date + i;
		EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF cpe_metrics FOR VALUES FROM (%L) TO (%L)',
			'cpe_metrics_' || to_char(d, 'YYYYMMDD'), d, d + 1);
		EXECUTE format('CREATE INDEX IF NOT EXISTS %I ON %I (cpe_id, ts)',
			'cpe_metrics_' || to_char(d, 'YYYYMMDD') || '_idx', 'cpe_metrics_' || to_char(d, 'YYYYMMDD'));
	END LOOP;
	FOR r IN SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid JOIN pg_class p ON p.oid = i.inhparent
		WHERE p.relname = 'cpe_metrics' AND c.relname ~ '^cpe_metrics_[0-9]{8}$'
		AND to_date(substring(c.relname from 13), 'YYYYMMDD') < current_date - keep_days LOOP
		EXECUTE format('DROP TABLE IF EXISTS %I', r.relname);
	END LOOP;
END $$ LANGUAGE plpgsql;

SELECT qacs_metrics_partitions(30);

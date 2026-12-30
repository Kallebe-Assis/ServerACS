-- Rede de recuperação: roteador resetado chega sem senha, por uma faixa de IP própria, e só recebe a configuração
-- depois que alguém libera. Nada daqui vira CPE no painel antes da liberação.
CREATE TABLE recovery_requests (
	id               bigserial PRIMARY KEY,
	oui              text NOT NULL DEFAULT '',
	serial           text NOT NULL,
	manufacturer     text NOT NULL DEFAULT '',
	product_class    text NOT NULL DEFAULT '',
	software_version text NOT NULL DEFAULT '',
	ip               inet NOT NULL,
	other_ip         inet,          -- o mesmo serial chamou de outro endereço: pode ser imitação
	other_ip_at      timestamptz,
	informs          bigint NOT NULL DEFAULT 0,
	first_seen_at    timestamptz NOT NULL DEFAULT now(), -- desta vez (recomeça se ele sumir por 30 minutos)
	last_seen_at     timestamptz NOT NULL DEFAULT now(),
	released_by      text NOT NULL DEFAULT '',
	released_until   timestamptz,
	released_ip      inet,          -- a liberação só vale para este endereço
	tasks            bigint[] NOT NULL DEFAULT '{}',
	note             text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX recovery_serial_idx ON recovery_requests (oui, upper(serial));
CREATE INDEX recovery_ip_idx ON recovery_requests (ip);

-- Roteadores bloqueados: a porta das CPEs derruba a conexão deles em qualquer rede, com ou sem a senha do ACS.
CREATE TABLE cpe_blocks (
	serial       text PRIMARY KEY CHECK (serial = upper(serial)),
	reason       text NOT NULL DEFAULT '',
	created_by   text NOT NULL DEFAULT '',
	created_at   timestamptz NOT NULL DEFAULT now(),
	hits         bigint NOT NULL DEFAULT 0,
	last_ip      inet,
	last_seen_at timestamptz
);

UPDATE roles SET permissions = permissions || '{recovery.manage}'::text[] WHERE builtin IN ('admin','engineering','support');

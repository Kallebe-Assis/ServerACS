-- Gestão das CPEs: Wi-Fi, PPPoE, firmware, padrão de fábrica e configuração automática.
-- Senhas de uma ação ficam cifradas aqui e são apagadas quando ela termina (params só tem o que pode ser mostrado).
ALTER TABLE cpe_tasks ADD COLUMN secret_enc bytea;

CREATE TABLE firmwares (
	id               bigserial PRIMARY KEY,
	name             text NOT NULL,
	version          text NOT NULL,
	manufacturer     text NOT NULL,
	product_class    text NOT NULL,
	hardware_version text NOT NULL DEFAULT '',
	size             bigint NOT NULL,
	sha256           text NOT NULL,
	uploaded_by      text NOT NULL DEFAULT '',
	created_at       timestamptz NOT NULL DEFAULT now()
);
-- O arquivo fica no banco, em pedaços: o painel recebe e a porta das CPEs entrega, em processos separados.
CREATE TABLE firmware_chunks (
	firmware_id bigint NOT NULL REFERENCES firmwares(id) ON DELETE CASCADE,
	n           int NOT NULL,
	data        bytea NOT NULL,
	PRIMARY KEY (firmware_id, n)
);
ALTER TABLE firmware_chunks ALTER COLUMN data SET STORAGE EXTERNAL;

-- Configuração automática: o que gravar na CPE deste serial quando ela chega nova ou resetada.
CREATE TABLE provisions (
	id         bigserial PRIMARY KEY,
	serial     text NOT NULL,
	config_enc bytea NOT NULL,
	created_by text NOT NULL DEFAULT '',
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX provisions_serial_idx ON provisions (upper(serial));

UPDATE roles SET permissions = permissions || '{cpes.wifi.write,cpes.pppoe.write,cpes.factory_reset,firmware.manage,ztp.manage}'::text[]
	WHERE builtin IN ('admin','engineering');
UPDATE roles SET permissions = permissions || '{cpes.wifi.write}'::text[] WHERE builtin = 'support';

-- a configuração automática acha a CPE pelo serial, sem diferenciar maiúsculas
CREATE INDEX cpes_serial_upper_idx ON cpes (upper(serial_number));

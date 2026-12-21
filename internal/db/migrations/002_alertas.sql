-- QuasarACS — alertas (roteiro §10.4, §15.6).

-- Regras editáveis. threshold/window_min têm significado por tipo:
--   signal_critical    threshold = saturação (RX acima disto, dBm); o limite de baixo é o "sinal crítico" da Adoção
--   signal_degradation threshold = queda em dB;            window_min = janela de comparação (padrão 24 h)
--   reboot_loop        threshold = nº de boots;           window_min = janela
--   mass_offline       threshold = nº de CPEs offline;    window_min = janela
--   high_temperature   threshold = °C
CREATE TABLE alert_rules (
	type       text PRIMARY KEY,
	enabled    boolean NOT NULL DEFAULT true,
	threshold  real    NOT NULL,
	window_min int     NOT NULL DEFAULT 0,
	updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO alert_rules(type, threshold, window_min) VALUES
	('signal_critical',    -8,   0),
	('signal_degradation',  3, 1440),
	('reboot_loop',         3,   60),
	('mass_offline',       30,   10),
	('high_temperature',   70,    0);

-- Ocorrências. scope identifica "o mesmo alerta": o id da CPE, ou um nome de grupo ('mass', 'disk').
-- Um alerta fica aberto enquanto a condição existe e fecha sozinho quando ela some; reconhecer só marca quem viu.
CREATE TABLE alerts (
	id           bigserial PRIMARY KEY,
	type         text NOT NULL,
	scope        text NOT NULL,
	cpe_id       uuid REFERENCES cpes(id) ON DELETE CASCADE,
	severity     text NOT NULL DEFAULT 'warning',   -- critical | warning
	status       text NOT NULL DEFAULT 'open',      -- open | closed
	title        text NOT NULL,
	detail       jsonb,
	opened_at    timestamptz NOT NULL DEFAULT now(),
	last_seen_at timestamptz NOT NULL DEFAULT now(),
	closed_at    timestamptz,
	ack_by       text NOT NULL DEFAULT '',
	ack_at       timestamptz
);
CREATE UNIQUE INDEX alerts_open_uq ON alerts(type, scope) WHERE status = 'open';
CREATE INDEX alerts_opened_idx ON alerts(opened_at DESC);
CREATE INDEX alerts_cpe_idx ON alerts(cpe_id) WHERE cpe_id IS NOT NULL;
CREATE INDEX cpe_events_type_ts_idx ON cpe_events(type, ts);

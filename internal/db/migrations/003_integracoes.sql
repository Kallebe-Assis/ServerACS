-- QuasarACS — integração com o NetQuasar (alertas por webhook) e índice para a consulta por MAC.

-- Controle de entrega dos alertas ao NetQuasar: um envio na abertura e outro no fechamento.
ALTER TABLE alerts ADD COLUMN nq_open_sent_at  timestamptz;
ALTER TABLE alerts ADD COLUMN nq_close_sent_at timestamptz;
ALTER TABLE alerts ADD COLUMN nq_attempts      int  NOT NULL DEFAULT 0;
ALTER TABLE alerts ADD COLUMN nq_next_try_at   timestamptz;
ALTER TABLE alerts ADD COLUMN nq_error         text NOT NULL DEFAULT '';
CREATE INDEX alerts_nq_pending_idx ON alerts (opened_at) WHERE nq_open_sent_at IS NULL OR (status = 'closed' AND nq_close_sent_at IS NULL);

CREATE INDEX cpes_mac_idx ON cpes (lower(mac_wan)) WHERE mac_wan <> '';

-- CPEs favoritas de cada usuário (coração na lista e na tela da CPE)
CREATE TABLE user_favorites (
  user_id    bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  cpe_id     uuid   NOT NULL REFERENCES cpes(id) ON DELETE CASCADE,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, cpe_id)
);
CREATE INDEX user_favorites_cpe_idx ON user_favorites(cpe_id);

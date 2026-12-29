-- Preferência de aparência de cada usuário ('' = automático, light, dark) e anotações da CPE (local, contato, avisos)
ALTER TABLE users ADD COLUMN theme text NOT NULL DEFAULT '';
ALTER TABLE cpes  ADD COLUMN notes text NOT NULL DEFAULT '';

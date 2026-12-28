#!/usr/bin/env bash
# Versão do código: MAIOR.MENOR do arquivo VERSION + quantidade de commits. Cada commit é uma versão nova
# (0.3.12, 0.3.13…), sem ninguém editar nada. Precisa do histórico completo (git clone sem --depth).
set -euo pipefail
cd "$(dirname "$0")/.."
BASE="$(tr -d '[:space:]' <VERSION)"
# safe.directory: clone feito por outro usuário (ex.: painel que clona e roda como root)
N="$(git -c safe.directory='*' rev-list --count HEAD 2>/dev/null || echo 0)"
echo "$BASE.$N"

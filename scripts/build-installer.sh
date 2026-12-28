#!/usr/bin/env bash
# Gera o pacote do instalador (anexado à Release pelo GitHub Actions; a Central baixa e envia ao servidor).
# O pacote não tem código-fonte: só scripts, docker-compose e Caddyfile. O programa vem na imagem Docker.
set -euo pipefail
cd "$(dirname "$0")/.."
VER="${QACS_BUILD_VERSION:-$(bash scripts/version.sh)}"
OUT=release/quasaracs-installer
rm -rf release && mkdir -p "$OUT"
cp scripts/install.sh scripts/uninstall.sh scripts/quasaracs-cli.sh deploy/docker-compose.yml deploy/Caddyfile.tmpl "$OUT/"
echo "$VER" >"$OUT/VERSION"
chmod 755 "$OUT"/*.sh
tar -C release -czf "release/quasaracs-${VER}-installer.tar.gz" quasaracs-installer
rm -rf "$OUT"
echo "release/quasaracs-${VER}-installer.tar.gz"

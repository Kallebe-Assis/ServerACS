#!/usr/bin/env bash
# Instala o QuasarACS só com o repositório clonado (Painel Origem › "Instalar do zero no servidor", ou à mão):
#
#   git clone https://github.com/Kallebe-Assis/ServerACS.git && sudo bash ServerACS/scripts/instalar.sh
#
# Não pergunta nada: lê as variáveis de ambiente (as de .env.example e as NQ_* da Central) e gera o .env com senhas
# aleatórias em /opt/quasaracs. Usa a imagem pronta deste commit; se ela não existir, compila aqui mesmo.
# A Central NQ não usa este arquivo: ela baixa o pacote da Release e roda o install.sh.
set -Eeuo pipefail
trap 'echo "::error:: Falhou antes de instalar (linha $LINENO): $BASH_COMMAND"; echo "::info:: O que fazer: confira a internet do servidor (getent hosts github.com) e rode de novo; nada foi alterado no QuasarACS."' ERR
[[ $(id -u) -eq 0 ]] || { echo "::error:: Rode como root (sudo)."; exit 1; }
ACTION="${1:-install}"
SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export NQ_DIR="${NQ_DIR:-/opt/quasaracs}"
export NQ_PORT="${NQ_PORT:-${QACS_PANEL_PORT:-0}}"
export NQ_LICENSE_KEY="${NQ_LICENSE_KEY:-${QACS_LICENSE_KEY:-}}" NQ_CENTRAL_URL="${NQ_CENTRAL_URL:-${QACS_CENTRAL_URL:-}}" NQ_PUBLIC_KEY="${NQ_PUBLIC_KEY:-${QACS_CENTRAL_PUBKEY:-}}"
g() { git -C "$SRC" -c safe.directory='*' "$@"; }

command -v git >/dev/null && command -v curl >/dev/null || { apt-get update -qq; apt-get install -y -qq git curl ca-certificates >/dev/null; }
[[ "$(g rev-parse --is-shallow-repository 2>/dev/null)" != true ]] || g fetch -q --unshallow || true # a versão conta os commits
SHA="$(g rev-parse HEAD)" || { echo "::error:: $SRC não é um clone do repositório."; exit 1; }
VER="$(bash "$SRC/scripts/version.sh")"

if [[ -z "${NQ_IMAGE:-}" ]]; then
  REPO="ghcr.io/kallebe-assis/serveracs"; NQ_IMAGE="$REPO:${SHA::7}"
  TOKEN="$(curl -fsS --max-time 15 "https://ghcr.io/token?scope=repository:${REPO#*/}:pull" 2>/dev/null | sed -E 's/.*"token":"([^"]+)".*/\1/' || true)"
  if ! curl -fsS -o /dev/null --max-time 15 -H "Authorization: Bearer $TOKEN" \
      -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.manifest.v1+json' \
      "https://ghcr.io/v2/${REPO#*/}/manifests/${SHA::7}" 2>/dev/null; then
    echo "::info:: Sem imagem pronta deste commit: ela será compilada neste servidor (alguns minutos)."
    BUILD=1
  fi
fi
export NQ_IMAGE NQ_IMAGE_TAG="${NQ_IMAGE##*:}"

TMP="$(mktemp -d /tmp/quasaracs-instalar.XXXXXX)"; trap 'rm -rf "$TMP"' EXIT
cp "$SRC"/scripts/{install,uninstall,quasaracs-cli}.sh "$SRC"/deploy/{docker-compose.yml,Caddyfile.tmpl} "$TMP/"
echo "$VER" >"$TMP/VERSION"
if [[ -n "${BUILD:-}" ]]; then
  bash "$TMP/install.sh" check
  command -v docker >/dev/null || { curl -fsSL https://get.docker.com -o "$TMP/get-docker.sh"; sh "$TMP/get-docker.sh" >/dev/null; }
  echo "::step:: Compilando a imagem"
  docker build -q -t "$NQ_IMAGE" --build-arg VERSION="$VER" --build-arg GIT_COMMIT="$SHA" \
    --build-arg BUILD_TIME="$(g log -1 --format=%cI)" --build-arg LICENSE_ENFORCE=true "$SRC" >/dev/null
  docker save "$NQ_IMAGE" | gzip -1 >"$TMP/image.tar.gz"; export QACS_IMAGE_TAR="$TMP/image.tar.gz"
fi
trap - ERR # daqui em diante quem explica é o install.sh
bash "$TMP/install.sh" "$ACTION"

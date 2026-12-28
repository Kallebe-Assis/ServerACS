#!/usr/bin/env bash
# Comando de manutenção no servidor: /usr/local/bin/quasaracs
set -euo pipefail
DIR="${QACS_DIR:-/opt/quasaracs}"
[[ -f "$DIR/.env" ]] || { echo "QuasarACS não encontrado em $DIR (defina QACS_DIR)."; exit 1; }
dc() { docker compose --project-directory "$DIR" -f "$DIR/docker-compose.yml" --env-file "$DIR/.env" "$@"; }
envget() { grep -E "^$1=" "$DIR/.env" | tail -1 | cut -d= -f2-; }

# Atualização pedida no painel (serviço quasaracs-update). O pedido vem de um container: só a tag e o token são lidos,
# com formato conferido, e o repositório é sempre o do .env.
painel_atualizar() {
  [[ $(id -u) -eq 0 ]] || { echo "Rode como root."; exit 1; }
  local P="$DIR/atualizacao/pedido/pedido" E="$DIR/atualizacao/estado" tag token repo img rc=0
  [[ -e "$P" || -L "$P" ]] || exit 0
  W="$(mktemp -d /tmp/quasaracs-atualizar.XXXXXX)"; trap 'rm -rf "$W"' EXIT
  if [[ -f "$P" && ! -L "$P" ]]; then head -c 1000 "$P" >"$W/pedido"; else : >"$W/pedido"; fi
  rm -rf "$P"
  tag="$(sed -n 's/^tag=//p' "$W/pedido" | head -1)"; token="$(sed -n 's/^token=//p' "$W/pedido" | head -1)"; rm -f "$W/pedido"
  rm -f "$E/resultado" "$E/alvo"; : >"$E/saida.log"; date +%s >"$E/inicio"; chmod 644 "$E"/*
  {
    echo "::step:: Baixando a versão do GitHub"
    if ! [[ "$tag" =~ ^(build-[0-9a-f]{7}|v[0-9]+\.[0-9]+\.[0-9]+)$ ]] || ! [[ -z "$token" || "$token" =~ ^[A-Za-z0-9_]{20,255}$ ]]; then
      echo "::error:: O pedido de atualização veio num formato inválido."; rc=1
    else
      repo="$(envget QACS_UPDATE_REPO || true)"; repo="${repo:-Kallebe-Assis/ServerACS}"; img="$(envget QACS_IMAGE)"
      if ! QACS_GITHUB_TOKEN="$token" QACS_GITHUB_API="$(envget QACS_GITHUB_API || true)" docker run --rm --user 0 \
          -e QACS_GITHUB_TOKEN -e QACS_GITHUB_API -v "$W:/out" "$img" fetch-release "$repo" "$tag" /out >"$W/versao" 2>"$W/erro"; then
        echo "::error:: $(sed -n 's/^erro: //p' "$W/erro" | head -1 | grep . || echo 'Não consegui baixar a versão.')"; rc=1
      else
        echo "::ok:: Versão $(sed -n 's/^version=//p' "$W/versao") baixada e conferida"
        mkdir "$W/pkg"; tar -xzf "$W/installer.tar.gz" -C "$W/pkg" --strip-components=1 || rc=1
      fi
    fi
  } >>"$E/saida.log" 2>&1
  if (( rc == 0 )); then
    local sha; sha="$(sed -n 's/^commit=//p' "$W/versao")"; [[ "$sha" =~ ^[0-9a-f]{7}$ ]] || sha="${tag#v}"
    export QACS_PAINEL=1 NQ_DIR="$DIR" NQ_IMAGE_TAG="$sha" NQ_IMAGE="${img%:*}:$sha"
    [[ -s "$W/image.tar.gz" ]] && export QACS_IMAGE_TAR="$W/image.tar.gz"
    bash "$W/pkg/install.sh" update </dev/null || rc=$?
  fi
  echo "$rc" >"$E/resultado"; chmod 644 "$E"/*
  return "$rc"
}

case "${1:-status}" in
  painel-atualizar) painel_atualizar ;;
  status)  echo "Versão $(envget QACS_VERSION) · faixa $(envget QACS_TIER) CPEs"; dc ps; curl -fsS "http://127.0.0.1:$(envget QACS_PANEL_PORT)/api/health"; echo ;;
  logs)    shift || true; dc logs --tail 200 -f "${@:-api}" ;;
  restart) dc restart ;;
  backup)  f="$DIR/backups/quasaracs-$(date +%Y%m%d-%H%M%S)-${2:-manual}.dump"
           # sem o histórico de métricas, se marcado em Configurações → Backup
           extra="$(dc exec -T api quasaracs backup-pgdump-args 2>/dev/null | tr -d '\r' || true)"
           dc exec -T -e EXTRA="$extra" postgres sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc $EXTRA' >"$f" && chmod 600 "$f" && echo "Backup: $f"
           ls -1t "$DIR"/backups/*-diario.dump 2>/dev/null | tail -n +8 | xargs -r rm -f
           # envia para o S3 (se ligado no painel); falha no envio não apaga o backup local
           dc exec -T api quasaracs backup-upload "$(basename "$f")" <"$f" || echo "Envio para o S3 não feito (veja Configurações → Backup)." ;;
  backup-upload) [[ -f "${2:-}" ]] || { echo "uso: quasaracs backup-upload ARQUIVO.dump"; exit 1; }
           dc exec -T api quasaracs backup-upload "$(basename "$2")" <"$2" ;;
  backups) ls -lh "$DIR/backups" ;;
  reset-password) [[ -n "${2:-}" ]] || { echo "uso: quasaracs reset-password EMAIL"; exit 1; }; dc exec api quasaracs reset-password "$2" ;;
  version) dc exec api quasaracs version ;;
  *) echo "uso: quasaracs status|logs [serviço]|restart|backup|backup-upload ARQUIVO|backups|reset-password EMAIL|version"; exit 1 ;;
esac

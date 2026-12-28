#!/usr/bin/env bash
# QuasarACS — desinstalação (padrão Central NQ, 01 §11.11): por padrão MANTÉM os dados (volumes do banco e a pasta
# com o .env e os backups) e só para/remove os containers. Apagar tudo só com --apagar-tudo.
#   bash uninstall.sh                 para e remove os containers (dados ficam)
#   bash uninstall.sh --apagar-tudo   remove também volumes (banco, Redis), a pasta, o comando e o timer de backup
set -Eeuo pipefail
export LC_ALL=C TERM=dumb NO_COLOR=1 COMPOSE_PROGRESS=plain COMPOSE_ANSI=never
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
DIR="${NQ_DIR:-/opt/quasaracs}"; DIR="${DIR%/}"
ALL=0; [[ "${1:-}" == "--apagar-tudo" || "${1:-}" == "--completa" ]] && ALL=1
[[ $(id -u) -eq 0 ]] || { echo "::error:: Rode como root."; exit 1; }
case "$DIR" in ""|/|/root|/home|/opt|/usr*|/etc*|/var|/var/lib|/var/log|/var/lib/docker*|/bin|/sbin|/lib*|/boot*|/dev*|/proc*|/sys*|/run*|/srv|/tmp|/mnt|/media)
  echo "::error:: Pasta recusada: '$DIR'."; exit 1 ;; esac
PROJECT="qacs-$(basename "$DIR" | tr -c 'a-zA-Z0-9_\n-' '-' | tr 'A-Z' 'a-z')"
export COMPOSE_PROJECT_NAME="$PROJECT"
echo "::step:: Parando o QuasarACS ($DIR)"
if [[ -f "$DIR/docker-compose.yml" ]] && command -v docker >/dev/null; then
  if (( ALL )); then
    docker compose --project-directory "$DIR" -f "$DIR/docker-compose.yml" --env-file "$DIR/.env" --profile https down -v --remove-orphans || true
  else
    docker compose --project-directory "$DIR" -f "$DIR/docker-compose.yml" --env-file "$DIR/.env" --profile https down --remove-orphans || true
  fi
fi
# sem os containers, o backup diário e a atualização pelo painel não têm o que fazer (reinstalar liga de novo)
if command -v systemctl >/dev/null; then systemctl disable --now quasaracs-backup.timer quasaracs-update.path >/dev/null 2>&1 || true; systemctl reset-failed "quasaracs*" >/dev/null 2>&1 || true; fi
rm -f /etc/systemd/system/quasaracs-backup.{service,timer} /etc/systemd/system/quasaracs-update.{service,path} \
  /etc/cron.d/quasaracs-backup /etc/cron.d/quasaracs-atualizar "$DIR/atualizacao/pedido/pedido"
if command -v systemctl >/dev/null; then systemctl daemon-reload >/dev/null 2>&1 || true; fi
if (( ALL )); then
  echo "::step:: Apagando arquivos"
  if [[ -f "$DIR/.env" ]] && command -v docker >/dev/null; then
    IMG="$(sed -n 's/^QACS_IMAGE=//p' "$DIR/.env" | tail -1)"
    [[ -z "$IMG" ]] || docker images "${IMG%:*}" --format '{{.Repository}}:{{.Tag}}' | xargs -r docker rmi >/dev/null 2>&1 || true
  fi
  rm -f /usr/local/bin/quasaracs
  rm -rf --one-file-system "$DIR"
  echo "::ok:: QuasarACS removido por completo (banco, Redis e pasta apagados)."
else
  echo "::ok:: Containers removidos. Dados mantidos: volumes Docker do projeto $PROJECT e a pasta $DIR (.env e backups). Para apagar tudo: bash uninstall.sh --apagar-tudo"
fi

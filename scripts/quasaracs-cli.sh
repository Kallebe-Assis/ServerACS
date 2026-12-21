#!/usr/bin/env bash
# Comando de manutenção no servidor: /usr/local/bin/quasaracs
set -euo pipefail
DIR="${QACS_DIR:-/opt/quasaracs}"
[[ -f "$DIR/.env" ]] || { echo "QuasarACS não encontrado em $DIR (defina QACS_DIR)."; exit 1; }
dc() { docker compose --project-directory "$DIR" -f "$DIR/docker-compose.yml" --env-file "$DIR/.env" "$@"; }
envget() { grep -E "^$1=" "$DIR/.env" | tail -1 | cut -d= -f2-; }
case "${1:-status}" in
  status)  echo "Versão $(envget QACS_VERSION) · faixa $(envget QACS_TIER) CPEs"; dc ps; curl -fsS "http://127.0.0.1:$(envget QACS_PANEL_PORT)/api/v1/health"; echo ;;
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

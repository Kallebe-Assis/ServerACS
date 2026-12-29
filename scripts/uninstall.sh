#!/usr/bin/env bash
# QuasarACS — desinstalação (padrão Central NQ, 01 §11.11): por padrão MANTÉM os dados (volumes do banco e a pasta
# com o .env e os backups) e só para/remove os containers. Apagar tudo só com --apagar-tudo.
#   bash uninstall.sh                             para e remove os containers (dados ficam; Instalar volta como estava)
#   bash uninstall.sh --apagar-tudo               remove também banco, Redis, pasta, comando e serviços. Antes, guarda
#                                                 uma cópia do banco e das chaves em /var/backups/quasaracs
#   bash uninstall.sh --apagar-tudo --sem-copia   sem essa cópia (não tem volta)
# Só diz que removeu depois de conferir. Pode ser rodado de novo quantas vezes precisar.
# Códigos: 0 removido (ou não havia nada) · 1 sobrou algo ou faltou a cópia, com o que fazer.
set -uo pipefail
export LC_ALL=C TERM=dumb NO_COLOR=1 COMPOSE_PROGRESS=plain COMPOSE_ANSI=never
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
DIR="${NQ_DIR:-/opt/quasaracs}"; DIR="${DIR%/}"
ALL=0 COPY=1
for a in "$@"; do case "$a" in --apagar-tudo|--completa) ALL=1 ;; --sem-copia) COPY=0 ;; "") ;; *) echo "::error:: Opção desconhecida: $a. Nada foi alterado."; exit 1 ;; esac; done
[[ $(id -u) -eq 0 ]] || { echo "::error:: Rode como root."; exit 1; }
case "$DIR" in ""|/|/root|/home|/opt|/usr*|/etc*|/var|/var/lib|/var/log|/var/lib/docker*|/bin|/sbin|/lib*|/boot*|/dev*|/proc*|/sys*|/run*|/srv|/tmp|/mnt|/media)
  echo "::error:: Pasta recusada: '$DIR'."; exit 1 ;; esac
[[ "$DIR" == /* && "$DIR" != *..* ]] || { echo "::error:: Pasta inválida: '$DIR'."; exit 1; }
PROJECT="qacs-$(basename "$DIR" | tr -c 'a-zA-Z0-9_\n-' '-' | tr 'A-Z' 'a-z')"
export COMPOSE_PROJECT_NAME="$PROJECT"
SAFE="/var/backups/quasaracs/$PROJECT.env"
mkdir -p /var/log/quasaracs; LOG="/var/log/quasaracs/uninstall-$(date +%Y%m%d-%H%M%S).log"
exec > >(tee -p -a "$LOG") 2>&1

LOCKDIR=/run/lock; [[ -w "$LOCKDIR" ]] || LOCKDIR=/tmp
exec 9>"$LOCKDIR/$PROJECT.lock"
flock -w 600 9 || { echo "::error:: Uma instalação ou atualização do QuasarACS está rodando. Espere terminar e tente de novo. Nada foi alterado."; exit 1; }

dc() { docker compose --project-directory "$DIR" -f "$DIR/docker-compose.yml" --env-file "$DIR/.env" --profile https "$@"; }
mine() { docker "$1" ls -q --filter "label=com.docker.compose.project=$PROJECT" 2>/dev/null; } # volume | network
boxes() { docker ps -aq --filter "label=com.docker.compose.project=$PROJECT" 2>/dev/null; }
full_env() { local k; for k in POSTGRES_PASSWORD REDIS_PASSWORD QACS_SESSION_SECRET QACS_DATA_KEY; do grep -qE "^$k=." "$1" 2>/dev/null || return 1; done; }
docker_ok() { command -v docker >/dev/null && docker info >/dev/null 2>&1; }

# os dados só podem ser conferidos e apagados com o Docker no ar
if command -v docker >/dev/null && ! docker_ok; then
  echo "::info:: O Docker está parado: ligando para remover direito."
  systemctl reset-failed docker >/dev/null 2>&1; systemctl start docker >/dev/null 2>&1
  for _ in $(seq 1 15); do if docker_ok; then break; fi; sleep 2; done
  if ! docker_ok; then
    echo "::error:: O Docker não sobe, então não dá para remover os containers. Nada foi alterado."
    echo "::info:: O que fazer: veja a causa com journalctl -u docker -n 50, corrija e desinstale de novo."
    exit 1
  fi
fi
if ! docker_ok && [[ ! -d "$DIR" ]] || { docker_ok && [[ -z "$(boxes)$(mine volume)" && ! -d "$DIR" ]]; }; then
  echo "::ok:: Não há QuasarACS neste servidor (projeto $PROJECT): nada a remover."; NOTHING=1
fi

if (( ALL && COPY )) && docker_ok && docker volume inspect "${PROJECT}_pgdata" >/dev/null 2>&1; then
  echo "::step:: Guardando uma cópia antes de apagar"
  OUT="/var/backups/quasaracs/removido-$(date +%Y%m%d-%H%M%S)"; mkdir -p "$OUT"; chmod 700 /var/backups/quasaracs "$OUT"
  # o banco é lido por um container à parte, com o volume: funciona mesmo com o .env ou o compose danificados
  U="$(sed -n 's/^POSTGRES_USER=//p' "$DIR/.env" 2>/dev/null | tail -1)"; U="${U:-quasaracs}"; B="$(sed -n 's/^POSTGRES_DB=//p' "$DIR/.env" 2>/dev/null | tail -1)"; B="${B:-quasaracs}"
  # shellcheck disable=SC2046
  docker stop -t 60 $(boxes) >/dev/null 2>&1
  docker rm -f "$PROJECT-copia" >/dev/null 2>&1
  GOOD=0
  if docker run -d --name "$PROJECT-copia" --network none -v "${PROJECT}_pgdata:/var/lib/postgresql/data" postgres:16-alpine >/dev/null; then
    for _ in $(seq 1 30); do if docker exec "$PROJECT-copia" pg_isready -q -U "$U" -d "$B" 2>/dev/null; then break; fi; sleep 2; done
    if docker exec "$PROJECT-copia" pg_dump -U "$U" -d "$B" -Fc >"$OUT/banco.dump" && docker exec -i "$PROJECT-copia" pg_restore -l <"$OUT/banco.dump" >/dev/null 2>&1; then GOOD=1; fi
    docker stop -t 60 "$PROJECT-copia" >/dev/null 2>&1; docker rm -f "$PROJECT-copia" >/dev/null 2>&1
  fi
  if full_env "$DIR/.env"; then cp "$DIR/.env" "$OUT/env"; elif full_env "$SAFE"; then cp "$SAFE" "$OUT/env"
  elif [[ -s "$DIR/.env" ]]; then cp "$DIR/.env" "$OUT/env"; fi
  chmod 600 "$OUT"/* 2>/dev/null
  if (( ! GOOD )); then
    rm -rf "$OUT"
    # shellcheck disable=SC2046
    docker start $(boxes) >/dev/null 2>&1
    echo "::error:: Não consegui copiar o banco, então NADA foi apagado e os containers foram religados."
    echo "::info:: Causa provável: disco cheio (df -h) ou banco danificado."
    echo "::info:: O que fazer: corrija e rode de novo. Se os dados não importam: quasaracs desinstalar --apagar-tudo --sem-copia"
    exit 1
  fi
  if full_env "$OUT/env"; then echo "::ok:: Banco e chaves guardados em $OUT"
  else echo "::info:: Banco guardado em $OUT, mas as chaves (.env) já estavam perdidas: numa volta, as senhas das CPEs terão de ser gravadas de novo."; fi
fi

[[ -n "${NOTHING:-}" ]] || echo "::step:: Parando o QuasarACS ($DIR)"
if docker_ok; then
  if [[ -f "$DIR/docker-compose.yml" && -f "$DIR/.env" ]]; then
    dc down --remove-orphans || echo "::info:: O docker compose não conseguiu: removendo um a um."
  fi
  # plano B: pelos rótulos, sem depender do compose nem do .env
  if [[ -n "$(boxes)" ]]; then boxes | xargs -r docker stop -t 60 >/dev/null 2>&1; boxes | xargs -r docker rm -f >/dev/null 2>&1; fi
  mine network | xargs -r docker network rm >/dev/null 2>&1
  if [[ -n "$(boxes)" ]]; then
    echo "::error:: Alguns containers não saíram:"; docker ps -a --filter "label=com.docker.compose.project=$PROJECT" --format '  {{.Names}} ({{.Status}})'
    echo "::info:: O que fazer: systemctl restart docker e desinstale de novo. Os dados continuam guardados."
    exit 1
  fi
fi
# sem os containers, o backup diário e a atualização pelo painel não têm o que fazer (reinstalar liga de novo)
if command -v systemctl >/dev/null; then systemctl disable --now quasaracs-backup.timer quasaracs-update.path quasaracs-ao-ligar.service >/dev/null 2>&1; systemctl reset-failed "quasaracs*" >/dev/null 2>&1; fi
rm -f /etc/systemd/system/quasaracs-backup.{service,timer} /etc/systemd/system/quasaracs-update.{service,path} \
  /etc/systemd/system/quasaracs-ao-ligar.service /etc/cron.d/quasaracs-ao-ligar /etc/cron.d/quasaracs-backup /etc/cron.d/quasaracs-atualizar "$DIR/atualizacao/pedido/pedido"
if command -v systemctl >/dev/null; then systemctl daemon-reload >/dev/null 2>&1; fi

if (( ALL )); then
  echo "::step:: Apagando os dados"
  if docker_ok; then
    IMG="$(sed -n 's/^QACS_IMAGE=//p' "$DIR/.env" 2>/dev/null | tail -1)"
    mine volume | xargs -r docker volume rm -f >/dev/null 2>&1
    [[ -z "$IMG" ]] || docker images "${IMG%:*}" --format '{{.Repository}}:{{.Tag}}' | xargs -r docker rmi >/dev/null 2>&1
    if [[ -n "$(mine volume)" ]]; then
      echo "::error:: Os containers saíram, mas estes volumes não puderam ser apagados:"; mine volume | sed 's/^/  /'
      echo "::info:: O que fazer: veja quem usa com docker ps -a --filter volume=NOME e rode de novo."
      exit 1
    fi
  fi
  rm -f /usr/local/bin/quasaracs /etc/apt/apt.conf.d/99quasaracs-ipv4 "$SAFE"
  cd / || true
  rm -rf --one-file-system "$DIR"
  if [[ -e "$DIR" ]]; then echo "::error:: A pasta $DIR não pôde ser apagada por completo (algo montado ou em uso nela). Rode de novo ou apague à mão."; exit 1; fi
  echo "::ok:: QuasarACS removido por completo (banco, Redis e pasta apagados)."
  if [[ -n "${OUT:-}" ]]; then echo "::info:: Mudou de ideia? A cópia está em $OUT (README, «Recuperar depois de apagar tudo»). Para apagá-la também: rm -rf $OUT"; fi
elif [[ -z "${NOTHING:-}" ]]; then
  echo "::ok:: QuasarACS removido, com os dados mantidos (banco no Docker, e $DIR com senhas e backups)."
  echo "::info:: Para voltar como estava, use Instalar. Para apagar tudo: quasaracs desinstalar --apagar-tudo"
fi
exit 0

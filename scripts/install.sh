#!/usr/bin/env bash
# QuasarACS — instalador no padrão "VM com Docker" da Central NQ (Central-NetQuasar/docs/padrao-projetos/02).
#
# Uso (a Central chama pelo lançador de projeto; também funciona à mão como root):
#   bash install.sh check     verifica o servidor e sai (0 ok · 2 incompatível), não altera nada
#   bash install.sh install   instala ou reinstala (mantém banco, senhas e chaves)
#   bash install.sh update    atualiza para a imagem de NQ_IMAGE (backup do banco antes; volta sozinho se falhar)
#   bash install.sh status    mostra containers e saúde
#   bash install.sh restart
#
# Variáveis da Central (01-contrato-central §5.1): NQ_ACTION, NQ_DIR, NQ_PORT, NQ_IMAGE, NQ_IMAGE_TAG, NQ_REG_HOST,
# NQ_REG_USER, NQ_REG_TOKEN (segredo), NQ_LICENSE_KEY (segredo), NQ_PUBLIC_KEY, NQ_CENTRAL_URL, NQ_PROJECT_VERSION,
# NQ_HOST_TYPE. QACS_IMAGE_TAR: imagem já baixada (docker save | gzip), usada no lugar do registro. Opcionais: QACS_TIER (500|2000|10000|50000), QACS_CWMP_PORT, QACS_DOMAIN + QACS_ACME_EMAIL (HTTPS).
#
# Saída com marcadores ::step:: ::info:: ::ok:: ::error:: ::check:: (01 §6). Códigos: 0 ok · 1 falha (com volta
# feita) · 2 incompatível, nada alterado · 143 interrompido.
set -Eeuo pipefail
export DEBIAN_FRONTEND=noninteractive LC_ALL=C TERM=dumb NO_COLOR=1 COMPOSE_PROGRESS=plain COMPOSE_ANSI=never BUILDKIT_PROGRESS=plain
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ACTION="${1:-${NQ_ACTION:-}}"
DIR="${NQ_DIR:-/opt/quasaracs}"
DIR="${DIR%/}"
PROJECT="qacs-$(basename "$DIR" | tr -c 'a-zA-Z0-9_\n-' '-' | tr 'A-Z' 'a-z')"
export COMPOSE_PROJECT_NAME="$PROJECT"
ON_FAIL=""

step()  { echo "::step:: $*"; }
info()  { echo "::info:: $*"; }
ok()    { echo "::ok:: $*"; }
err()   { echo "::error:: $*"; }
check() { echo "::check:: $1|$2|$3"; }   # ok|warn|fail , nome , detalhe

on_err() {
  local rc=$? line=${BASH_LINENO[0]:-?}
  trap - ERR
  err "Falhou na linha $line: ${BASH_COMMAND} (código $rc)"
  [[ -n "$ON_FAIL" ]] && "$ON_FAIL" || true
  exit 1
}
trap on_err ERR
trap 'trap - ERR; err "Interrompido."; [[ -n "$ON_FAIL" ]] && "$ON_FAIL" || true; exit 143' TERM INT HUP

[[ $(id -u) -eq 0 ]] || { err "Rode como root."; exit 1; }
case "$ACTION" in check|install|update|status|restart) ;; *) err "Ação inválida '${ACTION}' (use check, install, update, status ou restart)."; exit 1 ;; esac

# proteção de pasta (01 §11.12)
case "$DIR" in
  ""|/|/root|/home|/opt|/usr|/usr/*|/etc|/etc/*|/var|/var/lib|/var/log|/var/lib/docker*|/bin|/sbin|/lib*|/boot*|/dev*|/proc*|/sys*|/run*|/srv|/tmp|/mnt|/media)
    err "Pasta de instalação recusada: '$DIR'. Use algo como /opt/quasaracs."; exit 2 ;;
esac
[[ "$DIR" == /* && "$DIR" != *..* && $(tr -cd '/' <<<"$DIR" | wc -c) -ge 2 ]] || { err "Pasta de instalação inválida: '$DIR'."; exit 2; }

LOGDIR=/var/log/quasaracs; mkdir -p "$LOGDIR"; chmod 750 "$LOGDIR"
LOG="$LOGDIR/$ACTION-$(date +%Y%m%d-%H%M%S).log"
exec > >(tee -a "$LOG") 2>&1
ls -1t "$LOGDIR"/*.log 2>/dev/null | tail -n +31 | xargs -r rm -f || true

dc() { docker compose --project-directory "$DIR" -f "$DIR/docker-compose.yml" --env-file "$DIR/.env" "$@"; }
envget() { [[ -f "$DIR/.env" ]] && grep -E "^$1=" "$DIR/.env" | tail -1 | cut -d= -f2- || true; }
envset() { # grava/atualiza KEY=valor no .env sem imprimir o valor
  local k="$1" v="$2" f="$DIR/.env"
  touch "$f"; chmod 600 "$f"
  if grep -qE "^$k=" "$f"; then
    local tmp; tmp="$(mktemp "$DIR/.env.XXXX")"
    awk -v k="$k" -v v="$v" -F= 'BEGIN{OFS="="} $1==k{print k"="v; next} {print}' "$f" >"$tmp" && chmod 600 "$tmp" && mv "$tmp" "$f"
  else
    printf '%s=%s\n' "$k" "$v" >>"$f"
  fi
}
# porta do painel: a do cadastro; sem ela, a que já está em uso; senão 8090
PANEL_PORT="${NQ_PORT:-0}"
[[ "$PANEL_PORT" =~ ^[0-9]+$ && "$PANEL_PORT" -gt 0 ]] || PANEL_PORT="$(envget QACS_PANEL_PORT)"
PANEL_PORT="${PANEL_PORT:-8090}"
PKG_VERSION="$(cat "$HERE/VERSION" 2>/dev/null || true)"
PKG_VERSION="${PKG_VERSION:-${NQ_PROJECT_VERSION:-${NQ_IMAGE_TAG:-?}}}"
rand() { tr -dc 'A-Za-z0-9' </dev/urandom | head -c "${1:-32}" || true; }

# ---------------------------------------------------------------- verificações
mem_mb() { awk '/MemTotal/{print int($2/1024)}' /proc/meminfo; }
port_busy() { [[ -n "$(ss -Hltn "sport = :$1" 2>/dev/null)" ]]; }
ours() { [[ -f "$DIR/docker-compose.yml" && -n "$(docker ps --filter "label=com.docker.compose.project=$PROJECT" -q 2>/dev/null)" ]]; }

# faixa de CPEs → recursos mínimos (roteiro §16)
tier() {
  local t="${QACS_TIER:-$(envget QACS_TIER)}"
  if [[ -z "$t" ]]; then
    local m; m=$(mem_mb)
    if (( m >= 15000 )); then t=50000; elif (( m >= 7500 )); then t=10000; else t=2000; fi
  fi
  echo "$t"
}

run_checks() {
  local fails=0 t m
  . /etc/os-release 2>/dev/null || true
  case "${ID:-}" in
    debian) if (( ${VERSION_ID%%.*} >= 11 )); then check ok Sistema "${PRETTY_NAME}"; else check fail Sistema "Debian ${VERSION_ID} (precisa 11 ou mais novo)"; fails=1; fi ;;
    ubuntu) if (( ${VERSION_ID%%.*} >= 20 )); then check ok Sistema "${PRETTY_NAME}"; else check fail Sistema "Ubuntu ${VERSION_ID} (precisa 20.04 ou mais novo)"; fails=1; fi ;;
    *) if [[ "${ID_LIKE:-}" == *debian* ]]; then check warn Sistema "${PRETTY_NAME:-?} (derivado do Debian, não homologado)"; else check fail Sistema "${PRETTY_NAME:-desconhecido} (use Debian 12)"; fails=1; fi ;;
  esac
  if [[ "$(uname -m)" == x86_64 ]]; then check ok Arquitetura x86_64; else check fail Arquitetura "$(uname -m) (a imagem é só amd64)"; fails=1; fi
  local virt; virt=$(systemd-detect-virt 2>/dev/null || echo none)
  case "$virt" in
    lxc*) check warn Virtualização "LXC: recomendado VM (Docker no LXC precisa de Nesting no Proxmox)" ;;
    openvz) check fail Virtualização "OpenVZ não suporta Docker"; fails=1 ;;
    docker|podman|wsl) check warn Virtualização "$virt (container/WSL: só para teste)" ;;
    *) check ok Virtualização "$virt" ;;
  esac
  t=$(tier); m=$(mem_mb)
  local need=1800 want=3800
  case "$t" in 500) need=1500; want=1900 ;; 2000) need=1800; want=3800 ;; 10000) need=3800; want=7600 ;; *) need=7600; want=15000 ;; esac
  if (( m >= want )); then check ok Memória "${m} MB (faixa de $t CPEs)"; elif (( m >= need )); then check warn Memória "${m} MB (para $t CPEs o recomendado é $((want/1000+1)) GB)"; else check fail Memória "${m} MB (mínimo $((need/1000+1)) GB para $t CPEs)"; fails=1; fi
  local free_gb; free_gb=$(df -BG --output=avail "$(dirname "$DIR")" 2>/dev/null | tail -1 | tr -dc 0-9); free_gb=${free_gb:-0}
  if (( free_gb >= 20 )); then check ok Disco "${free_gb} GB livres"; elif (( free_gb >= 10 )); then check warn Disco "${free_gb} GB livres (recomendado 20 GB ou mais; o histórico de 30 dias cresce com o nº de CPEs)"; else check fail Disco "${free_gb} GB livres (mínimo 10 GB)"; fails=1; fi
  if command -v systemctl >/dev/null; then check ok Init systemd; else check warn Init "sem systemd (o backup diário vai para o cron)"; fi
  local cw="${QACS_CWMP_PORT:-$(envget QACS_CWMP_PORT)}"; cw=${cw:-7547}
  for p in "$cw" "$PANEL_PORT"; do
    if ! port_busy "$p"; then check ok "Porta $p" livre
    elif ours; then check ok "Porta $p" "já é desta instalação"
    else check fail "Porta $p" "ocupada por outro programa ($(ss -Hltnp "sport = :$p" 2>/dev/null | grep -o 'users:(("[^"]*' | head -1 | cut -d'"' -f2))"; fails=1; fi
  done
  if [[ -n "${NQ_CENTRAL_URL:-}" ]]; then
    local c; c=$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 "${NQ_CENTRAL_URL%/}/healthz" || echo 000)
    if [[ "$c" == 200 ]]; then check ok "Central NQ" "alcançável"; else check fail "Central NQ" "não respondeu ($c): sem ela a licença bloqueia o painel"; fails=1; fi
  fi
  local reg="${NQ_REG_HOST:-ghcr.io}" c2
  c2=$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 "https://$reg/v2/" || echo 000)
  if [[ "$c2" == 200 || "$c2" == 401 ]]; then check ok "Registro de imagens" "$reg"; else check fail "Registro de imagens" "$reg não respondeu ($c2): confira DNS/firewall de saída"; fails=1; fi
  if command -v docker >/dev/null; then
    local dv; dv=$(docker version --format '{{.Server.Version}}' 2>/dev/null) || dv=""
    [[ "$dv" =~ ^[0-9]+ ]] || dv=0
    if (( ${dv%%.*} >= 20 )); then check ok Docker "$dv"; else check warn Docker "versão $dv (será atualizado/instalado)"; fi
  else
    local g; g=$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 https://get.docker.com || echo 000)
    if [[ "$g" == 200 ]]; then check ok Docker "não instalado (será instalado)"; else check fail Docker "não instalado e get.docker.com inacessível ($g)"; fails=1; fi
  fi
  [[ -f "$DIR/.env" ]] && check ok "Instalação existente" "$DIR: banco, senhas e chaves serão mantidos"
  return $fails
}

# ---------------------------------------------------------------- estado da atualização (lido pelo painel)
# atualizacao/estado é só do root (o container monta como leitura); atualizacao/pedido é onde o painel grava o pedido.
UPD="$DIR/atualizacao"
update_dirs() {
  mkdir -p "$UPD/estado" "$UPD/pedido"
  chown root:root "$UPD" "$UPD/estado"; chmod 755 "$UPD" "$UPD/estado"
  chown 10001:10001 "$UPD/pedido"; chmod 700 "$UPD/pedido"
}
state_begin() {
  update_dirs
  if [[ -z "${QACS_PAINEL:-}" ]]; then # pedido pelo painel: o comando quasaracs já começou o registro
    rm -f "$UPD/estado/resultado"; : >"$UPD/estado/saida.log"; date +%s >"$UPD/estado/inicio"
  fi
  echo "$PKG_VERSION" >"$UPD/estado/alvo"
  chmod 644 "$UPD"/estado/*
  exec > >(tee -a "$UPD/estado/saida.log") 2>&1
  trap 'rc=$?; echo $rc >"$UPD/estado/resultado"; chmod 644 "$UPD/estado/resultado"' EXIT
}

# ---------------------------------------------------------------- etapas
ensure_docker() {
  if ! command -v docker >/dev/null; then
    step "Instalando o Docker"
    apt-get update -qq && apt-get install -y -qq ca-certificates curl >/dev/null
    curl -fsSL https://get.docker.com -o /tmp/qacs-get-docker.sh
    sh /tmp/qacs-get-docker.sh >/tmp/qacs-docker-install.log 2>&1 || { err "Falha ao instalar o Docker (veja /tmp/qacs-docker-install.log)."; exit 1; }
  fi
  docker compose version >/dev/null 2>&1 || apt-get install -y -qq docker-compose-plugin >/dev/null
  systemctl enable --now docker >/dev/null 2>&1 || true
  docker info >/dev/null 2>&1 || { err "O serviço do Docker não respondeu."; exit 1; }
}

guard_project() {
  local other
  other=$(docker ps -a --filter "label=com.docker.compose.project=$PROJECT" --format '{{.Label "com.docker.compose.project.working_dir"}}' 2>/dev/null | sort -u | grep -v "^$DIR\$" || true)
  [[ -z "$other" ]] || { err "Já existe um projeto Docker '$PROJECT' de outra pasta ($other). Use outra pasta de instalação."; exit 2; }
}

write_env() {
  step "Configurando o .env"
  umask 077
  mkdir -p "$DIR" "$DIR/backups"; chmod 700 "$DIR" "$DIR/backups"
  ( umask 022; update_dirs )
  [[ -n "$(envget POSTGRES_PASSWORD)" ]] || { envset POSTGRES_USER quasaracs; envset POSTGRES_DB quasaracs; envset POSTGRES_PASSWORD "$(rand 32)"; }
  [[ -n "$(envget REDIS_PASSWORD)" ]] || envset REDIS_PASSWORD "$(rand 32)"
  [[ -n "$(envget QACS_SESSION_SECRET)" ]] || envset QACS_SESSION_SECRET "$(rand 48)"
  # QACS_DATA_KEY cifra as senhas gravadas nas CPEs: gerada uma única vez e NUNCA trocada
  [[ -n "$(envget QACS_DATA_KEY)" ]] || envset QACS_DATA_KEY "$(rand 48)"
  envset COMPOSE_PROJECT_NAME "$PROJECT"
  envset QACS_IMAGE "$NQ_IMAGE"
  envset QACS_VERSION "$PKG_VERSION"
  envset QACS_PANEL_PORT "$PANEL_PORT"
  [[ -n "$(envget QACS_CWMP_PORT)" ]] || envset QACS_CWMP_PORT "${QACS_CWMP_PORT:-7547}"
  local t; t=$(tier); envset QACS_TIER "$t"
  case "$t" in 500|2000) envset QACS_WORKERS 4; envset PG_SHARED_BUFFERS 256MB ;; 10000) envset QACS_WORKERS 8; envset PG_SHARED_BUFFERS 1GB ;; *) envset QACS_WORKERS 16; envset PG_SHARED_BUFFERS 3GB ;; esac
  [[ -n "${NQ_LICENSE_KEY:-}" ]] && envset QACS_LICENSE_KEY "$NQ_LICENSE_KEY"
  [[ -n "${NQ_CENTRAL_URL:-}" ]] && envset QACS_CENTRAL_URL "$NQ_CENTRAL_URL"
  [[ -n "${NQ_PUBLIC_KEY:-}" ]] && envset QACS_CENTRAL_PUBKEY "$NQ_PUBLIC_KEY"
  local dom="${QACS_DOMAIN:-$(envget QACS_DOMAIN)}"
  if [[ -n "$dom" ]]; then
    envset QACS_DOMAIN "$dom"; envset COMPOSE_PROFILES https; envset QACS_TRUSTED_PROXIES 172.16.0.0/12
    sed -e "s|__DOMAIN__|$dom|" -e "s|__ACME_EMAIL__|${QACS_ACME_EMAIL:-$(envget QACS_ACME_EMAIL)}|" "$HERE/Caddyfile.tmpl" >"$DIR/Caddyfile"
    [[ -n "${QACS_ACME_EMAIL:-}" ]] && envset QACS_ACME_EMAIL "$QACS_ACME_EMAIL"
  fi
  chmod 600 "$DIR/.env"
}

copy_files() {
  install -m 644 "$HERE/docker-compose.yml" "$DIR/docker-compose.yml"
  sed "s|:-/opt/quasaracs}|:-$DIR}|" "$HERE/quasaracs-cli.sh" >/usr/local/bin/.quasaracs.novo
  chmod 755 /usr/local/bin/.quasaracs.novo; mv -f /usr/local/bin/.quasaracs.novo /usr/local/bin/quasaracs
  [[ -f "$HERE/VERSION" ]] && install -m 644 "$HERE/VERSION" "$DIR/VERSION.instalador" || true
}

pull_images() {
  step "Baixando as imagens"
  local reg="${NQ_REG_HOST:-${NQ_IMAGE%%/*}}" logged=0
  if [[ -n "${QACS_IMAGE_TAR:-}" ]]; then
    local loaded img
    loaded="$(docker load -i "$QACS_IMAGE_TAR" | sed -n 's/^Loaded image: //p' | head -1)"
    [[ -n "$loaded" ]] || { err "A imagem baixada está corrompida."; return 1; }
    [[ "$loaded" == "$NQ_IMAGE" ]] || { docker tag "$loaded" "$NQ_IMAGE"; docker rmi "$loaded" >/dev/null 2>&1 || true; }
    while read -r img; do # banco, fila e proxy: só se a versão nova trocou a imagem deles
      docker image inspect "$img" >/dev/null 2>&1 || docker pull -q "$img" || { err "Não consegui baixar $img."; return 1; }
    done < <(dc config --images | sort -u)
    ok "Imagem $NQ_IMAGE pronta"
    return 0
  fi
  if [[ -n "${NQ_REG_TOKEN:-}" ]]; then
    # token sem permissão de pacotes não impede: a imagem pública baixa sem login
    if printf '%s' "$NQ_REG_TOKEN" | docker login "$reg" -u "${NQ_REG_USER:-token}" --password-stdin >/dev/null 2>&1; then logged=1
    else info "O registro $reg recusou o token: tentando sem login."; fi
  fi
  local i rc=1
  for i in 1 2 3; do
    if dc pull "$@" >/tmp/qacs-pull.log 2>&1; then rc=0; grep -E ' (Pulled|Error)' /tmp/qacs-pull.log || true; break; fi
    grep -v -i -E 'password|Downloading|Extracting' /tmp/qacs-pull.log | tail -5 || true
    if (( logged )); then docker logout "$reg" >/dev/null 2>&1 || true; logged=0; info "Falhou com o token; tentando sem login."; continue; fi
    (( i < 3 )) && { info "Tentativa $i de baixar falhou; tentando de novo em 10 s."; sleep 10; }
  done
  (( logged )) && docker logout "$reg" >/dev/null 2>&1 || true
  [[ $rc -eq 0 ]] || { err "Não consegui baixar $NQ_IMAGE (imagem ainda não gerada pelo GitHub Actions, sem internet, ou imagem privada e token sem read:packages)."; return 1; }
}

wait_health() {
  step "Aguardando o sistema responder"
  local i why="O sistema não respondeu em 3 minutos"
  for i in $(seq 1 90); do
    if curl -fsS --max-time 3 "http://127.0.0.1:$PANEL_PORT/api/health" >/dev/null 2>&1 \
      && dc exec -T cwmp quasaracs healthcheck >/dev/null 2>&1 && [[ -n "$(dc ps --status running -q worker 2>/dev/null)" ]]; then
      ok "Porta CWMP (CPEs) e gravação no banco funcionando"
      ok "Painel respondendo em http://$(hostname -I 2>/dev/null | awk '{print $1}'):$PANEL_PORT"
      return 0
    fi
    # caindo em ciclo: não adianta esperar os 3 minutos
    if dc ps -aq api cwmp worker 2>/dev/null | xargs -r docker inspect -f '{{.RestartCount}}' 2>/dev/null | awk '$1>=8{f=1} END{exit !f}'; then why="O sistema está caindo ao iniciar"; break; fi
    sleep 2
  done
  err "$why. Últimas linhas:"
  dc logs --tail 30 api cwmp worker 2>&1 | sed -E 's/(PASSWORD|SECRET|KEY|TOKEN)=[^ ]+/\1=••••/g' || true
  return 1
}

backup_db() { # $1 = motivo
  local f
  f="$DIR/backups/quasaracs-$(date +%Y%m%d-%H%M%S)-$1.dump"
  dc exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc' >"$f"
  [[ -s "$f" ]] && dc exec -T postgres pg_restore -l <"$f" >/dev/null 2>&1 || { rm -f "$f"; return 1; }
  chmod 600 "$f"
  ls -1t "$DIR"/backups/*.dump 2>/dev/null | tail -n +11 | xargs -r rm -f || true
  echo "$f"
}

install_backup_timer() {
  command -v systemctl >/dev/null || { echo "40 2 * * * root /usr/local/bin/quasaracs backup diario >/dev/null 2>&1" >/etc/cron.d/quasaracs-backup; return; }
  cat >/etc/systemd/system/quasaracs-backup.service <<UNIT
[Unit]
Description=QuasarACS - backup diário do banco
[Service]
Type=oneshot
Nice=10
IOSchedulingClass=idle
Environment=QACS_DIR=$DIR
ExecStart=/usr/local/bin/quasaracs backup diario
UNIT
  cat >/etc/systemd/system/quasaracs-backup.timer <<UNIT
[Unit]
Description=QuasarACS - backup diário do banco
[Timer]
OnCalendar=*-*-* 02:40
RandomizedDelaySec=30min
Persistent=true
[Install]
WantedBy=timers.target
UNIT
  systemctl daemon-reload && systemctl enable --now quasaracs-backup.timer >/dev/null 2>&1 || true
}

# Atualização pelo painel: o systemd vigia a pasta de pedidos e chama o comando quasaracs (sem systemd: cron de 1 min).
install_update_agent() {
  if ! command -v systemctl >/dev/null || [[ ! -d /run/systemd/system ]]; then
    echo "* * * * * root /usr/local/bin/quasaracs painel-atualizar >/dev/null 2>&1" >/etc/cron.d/quasaracs-atualizar
  else
    cat >/etc/systemd/system/quasaracs-update.service <<UNIT
[Unit]
Description=QuasarACS - atualização pedida no painel
[Service]
Type=oneshot
Environment=QACS_DIR=$DIR
Environment=HOME=/root
# o resultado vai para atualizacao/estado: uma volta automática não deixa o serviço marcado como falho
ExecStart=-/usr/local/bin/quasaracs painel-atualizar
TimeoutStartSec=45min
UNIT
    cat >/etc/systemd/system/quasaracs-update.path <<UNIT
[Unit]
Description=QuasarACS - espera pedidos de atualização do painel
[Path]
PathExists=$UPD/pedido/pedido
[Install]
WantedBy=multi-user.target
UNIT
    systemctl daemon-reload
    systemctl enable --now quasaracs-update.path >/dev/null 2>&1 || { info "Atualização pelo painel desligada (o systemd recusou o serviço). A Central continua atualizando."; return 0; }
  fi
  echo 1 >"$UPD/estado/agente"; chmod 644 "$UPD/estado/agente"
}

# guarda só a imagem em uso e a anterior
clean_images() {
  local cur prev repo img
  cur="$(envget QACS_IMAGE)"; prev="$(envget QACS_PREV_IMAGE)"; repo="${cur%:*}"
  while read -r img; do
    [[ "$img" == "$cur" || "$img" == "$prev" ]] || docker rmi "$img" >/dev/null 2>&1 || true
  done < <(docker images "$repo" --format '{{.Repository}}:{{.Tag}}')
  docker image prune -f >/dev/null 2>&1 || true
}

# ---------------------------------------------------------------- ações
do_install() {
  step "Verificando a compatibilidade"
  run_checks || { err "Servidor incompatível: veja os itens ✖ acima. Nada foi alterado."; exit 2; }
  [[ -n "${NQ_IMAGE:-}" ]] || { err "Sem imagem: cadastre «Imagem Docker privada» no projeto QuasarACS na Central (ou o campo image do nq-project.json)."; exit 1; }
  step "Preparando o sistema"
  ensure_docker
  guard_project
  local reinstall=0; [[ -f "$DIR/.env" ]] && reinstall=1
  write_env
  copy_files
  pull_images
  if (( reinstall )) && [[ -n "$(dc ps -q postgres 2>/dev/null)" ]]; then
    step "Backup do banco antes de reinstalar"
    backup_db antes-de-reinstalar >/dev/null || info "Backup não feito (banco fora do ar)."
  fi
  step "Subindo os containers"
  dc up -d --pull never --remove-orphans
  wait_health
  step "Finalizando"
  install_backup_timer
  install_update_agent
  if [[ "$(dc logs api 2>&1)" == *'licença: BLOQUEADA'* ]]; then info "A Central bloqueou a licença: o painel mostra a tela de bloqueio (as CPEs continuam atendidas)."; fi
  if (( reinstall )); then ok "Reinstalado — versão $(envget QACS_VERSION), com os dados mantidos."
  else ok "Instalação concluída — versão $(envget QACS_VERSION). Abra o painel para criar o primeiro administrador."; fi
}

rollback_update() {
  ON_FAIL=""
  step "Voltando para a versão anterior"
  local prev; prev="$(envget QACS_PREV_IMAGE)"
  [[ -n "$prev" ]] || { err "Sem versão anterior guardada."; return; }
  envset QACS_IMAGE "$prev"; envset QACS_VERSION "$(envget QACS_PREV_VERSION)"
  [[ -f "$DIR/docker-compose.yml.anterior" ]] && cp -f "$DIR/docker-compose.yml.anterior" "$DIR/docker-compose.yml"
  dc up -d --pull never cwmp api worker || true
  if ! wait_health && [[ -n "${BACKUP_FILE:-}" ]]; then
    info "A versão anterior não subiu com o banco migrado: restaurando o backup $BACKUP_FILE"
    dc stop cwmp api worker || true
    dc exec -T postgres sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' <"$BACKUP_FILE" || true
    dc up -d --pull never cwmp api worker || true
    wait_health || err "Rollback falhou. Backup do banco: $BACKUP_FILE"
  fi
  step "Conclusão"
  err "A atualização falhou e o sistema voltou para $(envget QACS_VERSION)."
}

do_update() {
  [[ -f "$DIR/docker-compose.yml" && -f "$DIR/.env" ]] || { err "QuasarACS não está instalado em $DIR (use Instalar)."; exit 1; }
  [[ -n "${NQ_IMAGE:-}" ]] || { err "Sem imagem (NQ_IMAGE)."; exit 1; }
  ensure_docker
  guard_project
  local from; from="$(envget QACS_VERSION)"
  state_begin
  step "Atualizando de ${from:-?} para $PKG_VERSION"
  [[ -z "${NQ_PROJECT_VERSION:-}" || "$NQ_PROJECT_VERSION" == "$PKG_VERSION" ]] || info "Na Central esta versão é a $NQ_PROJECT_VERSION."
  local free_gb; free_gb=$(df -BG --output=avail /var/lib/docker 2>/dev/null | tail -1 | tr -dc 0-9)
  if (( ${free_gb:-0} < 3 )); then docker image prune -f >/dev/null 2>&1 || true; fi
  step "Backup do banco antes de atualizar"
  BACKUP_FILE="$(backup_db "antes-de-$PKG_VERSION")" || { err "Backup do banco falhou: atualização cancelada (nada foi alterado)."; exit 1; }
  ok "Backup: $BACKUP_FILE"
  envset QACS_PREV_IMAGE "$(envget QACS_IMAGE)"; envset QACS_PREV_VERSION "$from"
  cp -f "$DIR/docker-compose.yml" "$DIR/docker-compose.yml.anterior"
  write_env
  copy_files
  dc config -q
  ON_FAIL=rollback_update
  pull_images cwmp api worker
  step "Trocando os containers"
  dc up -d --pull never --remove-orphans
  wait_health
  ON_FAIL=""
  step "Finalizando"
  clean_images
  install_backup_timer
  install_update_agent
  ok "Atualizado para $(envget QACS_VERSION) (anterior guardada: ${from:-?})"
}

do_status() {
  [[ -f "$DIR/.env" ]] || { info "Não instalado em $DIR."; exit 0; }
  echo "Versão: $(envget QACS_VERSION)  Imagem: $(envget QACS_IMAGE)  Faixa: $(envget QACS_TIER) CPEs"
  dc ps -a
  curl -fsS --max-time 3 "http://127.0.0.1:$(envget QACS_PANEL_PORT)/api/health" && echo || echo "painel sem resposta"
}

LOCKDIR=/run/lock; [[ -w "$LOCKDIR" ]] || LOCKDIR=/tmp
exec 9>"$LOCKDIR/$PROJECT.lock"
flock -w 600 9 || { err "Outra operação do QuasarACS está rodando neste servidor."; exit 1; }

case "$ACTION" in
  check)   step "Verificando a compatibilidade"; if run_checks; then ok "Servidor compatível"; else err "Servidor incompatível"; exit 2; fi ;;
  install) do_install ;;
  update)  do_update ;;
  status)  do_status ;;
  restart) step "Reiniciando"; dc restart; wait_health ;;
esac

#!/usr/bin/env bash
# QuasarACS — instalador no padrão "VM com Docker" da Central NQ (Central-NetQuasar/docs/padrao-projetos/02).
#
# Uso (a Central chama pelo lançador de projeto; também funciona à mão como root):
#   bash install.sh check     verifica o servidor e sai (0 ok · 2 incompatível), não altera nada
#   bash install.sh install   instala ou reinstala (mantém banco, senhas e chaves)
#   bash install.sh update    atualiza para a imagem de NQ_IMAGE (backup do banco antes; volta sozinho se falhar)
#   bash install.sh status    mostra containers e saúde
#   bash install.sh restart
#   bash install.sh diagnose  mostra o que está errado e o que fazer (não altera nada)  = quasaracs diagnostico
#   bash install.sh repair    recupera o que faltar e sobe de novo, com os dados mantidos = quasaracs reparar
#
# Regra deste script: todo erro diz o que houve, a causa provável, o que fazer e em que estado o servidor ficou.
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
CURL4=() APT4=()          # preenchidos quando o IPv6 do servidor não tem saída
STATE="Nada foi alterado."  # em que pé o servidor fica se der erro agora
SAFE="/var/backups/quasaracs/$PROJECT.env" # cópia das senhas e chaves, fora da pasta de instalação

step()  { echo "::step:: $*"; }
info()  { echo "::info:: $*"; }
ok()    { echo "::ok:: $*"; }
err()   { echo "::error:: $*"; }
check() { echo "::check:: $1|$2|$3"; }   # ok|warn|fail , nome , detalhe
help_() { info "Causa provável: $1"; info "O que fazer: $2"; }

on_err() {
  local rc=$? line=${BASH_LINENO[0]:-?} cmd="$BASH_COMMAND"
  if (( BASH_SUBSHELL > 0 )); then exit "$rc"; fi # quem explica e desfaz é o script principal
  trap - ERR
  err "Uma etapa falhou (linha $line, código $rc): $cmd"
  hint "$(tail -n 60 "${LOG:-/dev/null}" 2>/dev/null || true)" || info "O que fazer: rode a mesma ação de novo; ela continua de onde parou. Se repetir, no servidor: quasaracs diagnostico"
  finish_fail
  exit 1
}
stop_fail() { trap - ERR; finish_fail; exit 1; } # o erro já foi explicado
finish_fail() {
  if [[ -n "$ON_FAIL" ]]; then "$ON_FAIL" || true; fi
  info "Situação do servidor: $STATE"
  info "Registro completo: ${LOG:-?}"
}
# reconhece erros comuns num texto e explica; devolve 1 se não reconheceu
hint() {
  local t="$1"
  case "$t" in
    *"o space left on device"*) help_ "o disco do servidor encheu." "libere espaço (df -h; docker system df) ou aumente o disco da VM e rode de novo." ;;
    *"port is already allocated"*|*"address already in use"*) help_ "outro programa já usa a porta do painel ou das CPEs." "veja quem é com: ss -ltnp. Pare o programa, ou troque a «Porta do sistema» no cadastro do servidor na Central." ;;
    *"password authentication failed"*) help_ "a senha do banco no .env não é a que o banco conhece." "recupere o .env original (há uma cópia em $SAFE) e rode: quasaracs reparar" ;;
    *"database files are incompatible"*) help_ "o banco foi criado por outra versão do PostgreSQL." "não apague o volume; fale com o fornecedor levando o último backup de $DIR/backups." ;;
    *"toomanyrequests"*) help_ "o Docker Hub limitou os downloads deste IP." "espere cerca de 1 hora e rode de novo." ;;
    *"no such host"*|*"emporary failure in name resolution"*|*"emporary failure resolving"*) help_ "o DNS do servidor não respondeu." "confira /etc/resolv.conf (teste: getent hosts github.com) e rode de novo." ;;
    *"apparmor"*|*"unprivileged"*"ermission denied"*) help_ "container LXC sem permissão para o Docker." "no Proxmox, ligue Nesting e keyctl no container, ou use uma VM (recomendado)." ;;
    *"Cannot connect to the Docker daemon"*) help_ "o serviço do Docker está parado." "rode: systemctl restart docker; se não subir: journalctl -u docker -n 50" ;;
    *"ermission denied"*"docker"*) help_ "o Docker recusou o acesso." "rode como root." ;;
    *) return 1 ;;
  esac
}
trap on_err ERR
trap 'trap - ERR; err "Interrompido."; finish_fail; exit 143' TERM INT HUP

[[ $(id -u) -eq 0 ]] || { err "Rode como root."; exit 1; }
case "$ACTION" in check|install|update|status|restart|repair|diagnose) ;; *) err "Ação inválida '${ACTION}' (use check, install, update, status, restart, repair ou diagnose)."; exit 1 ;; esac

# proteção de pasta (01 §11.12)
case "$DIR" in
  ""|/|/root|/home|/opt|/usr|/usr/*|/etc|/etc/*|/var|/var/lib|/var/log|/var/lib/docker*|/bin|/sbin|/lib*|/boot*|/dev*|/proc*|/sys*|/run*|/srv|/tmp|/mnt|/media)
    err "Pasta de instalação recusada: '$DIR'. Use algo como /opt/quasaracs."; exit 2 ;;
esac
[[ "$DIR" == /* && "$DIR" != *..* && $(tr -cd '/' <<<"$DIR" | wc -c) -ge 2 ]] || { err "Pasta de instalação inválida: '$DIR'."; exit 2; }

LOGDIR=/var/log/quasaracs; mkdir -p "$LOGDIR"; chmod 750 "$LOGDIR"
LOG="$LOGDIR/$ACTION-$(date +%Y%m%d-%H%M%S).log"
exec > >(tee -p -a "$LOG") 2>&1 # -p: se quem está lendo cair, o script termina o trabalho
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
ours() { [[ -n "$(docker ps --filter "label=com.docker.compose.project=$PROJECT" -q 2>/dev/null)" ]]; }

tcp() { timeout "${3:-5}" bash -c "</dev/tcp/$1/$2" 2>/dev/null; }
# código HTTP de um endereço (000 = sem resposta), com 3 tentativas; sem curl, só confere se a porta abre
http_code() {
  local c=000 i hp
  if command -v curl >/dev/null; then
    for i in 1 2 3; do
      c=$(curl "${CURL4[@]}" -s -o /dev/null -w '%{http_code}' --connect-timeout 5 --max-time 10 "$1" 2>/dev/null) || true
      if [[ "${c:-000}" != 000 ]]; then break; fi
      sleep 1
    done
  else
    hp="${1#*://}"; hp="${hp%%/*}"
    if [[ "$hp" != *:* ]]; then if [[ "$1" == http://* ]]; then hp="$hp:80"; else hp="$hp:443"; fi; fi
    if tcp "${hp%:*}" "${hp##*:}"; then c=200; fi
  fi
  echo "${c:-000}"
}
# Diz em que ponto a rede para: placa, gateway, NAT, DNS ou IPv6. 0 = tem internet.
net_checks() {
  local gw dev ip4 a
  read -r gw dev < <(ip -4 route show default 2>/dev/null | awk '{for(i=1;i<NF;i++){if($i=="via")g=$(i+1);if($i=="dev")d=$(i+1)} print (g?g:"-"),d; exit}') || true
  if [[ -z "${dev:-}" ]]; then check fail Rede "sem gateway IPv4: confira IP, máscara e gateway do servidor"; return 1; fi
  ip4=$(ip -4 -o addr show dev "$dev" scope global 2>/dev/null | awk '{print $4; exit}') || true
  a=$(getent ahostsv4 github.com 2>/dev/null | awk '{print $1; exit}') || true
  if [[ -n "$a" ]] && { tcp "$a" 443 || tcp "$a" 443; }; then
    check ok Rede "$ip4, gateway $gw, internet e DNS funcionando"
  elif tcp 1.1.1.1 443 || tcp 8.8.8.8 443; then
    if [[ -z "$a" ]]; then check fail Rede "há internet, mas o DNS não responde: confira /etc/resolv.conf (teste: getent hosts github.com)"
    else check fail Rede "há internet, mas github.com não responde: um firewall no caminho pode estar bloqueando"; fi
    return 1
  else
    if [[ "$gw" != - ]]; then
      ping -c 2 -W 1 "$gw" >/dev/null 2>&1 || true
      if ! grep -qE 'REACHABLE|STALE|DELAY|PROBE|PERMANENT' <<<"$(ip neigh show "$gw" dev "$dev" 2>/dev/null || true)"; then
        check fail Rede "o gateway $gw não responde a $ip4: confira a bridge e a VLAN (tag) da placa da VM, a máscara e se o IP não está repetido"; return 1
      fi
    fi
    check fail Rede "o gateway $gw responde, mas nada volta da internet: falta NAT ou liberação para ${ip4%/*} no roteador"; return 1
  fi
  if [[ -n "$(ip -6 route show default 2>/dev/null)" ]] && ! tcp 2606:4700:4700::1111 443 && ! tcp 2001:4860:4860::8888 443; then
    CURL4=(-4); APT4=(-o Acquire::ForceIPv4=true)
    check warn IPv6 "anunciado na rede, mas sem saída: a instalação usa só IPv4"
  fi
  return 0
}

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
  net_checks || fails=1
  for p in "$cw" "$PANEL_PORT"; do
    if ! port_busy "$p"; then check ok "Porta $p" livre
    elif ours; then check ok "Porta $p" "já é desta instalação"
    else check fail "Porta $p" "ocupada por outro programa ($(ss -Hltnp "sport = :$p" 2>/dev/null | grep -o 'users:(("[^"]*' | head -1 | cut -d'"' -f2)). $(if [[ "$p" == "$cw" ]]; then echo "Pare-o, ou grave QACS_CWMP_PORT=OUTRA em $DIR/.env antes de instalar"; else echo "Pare-o, ou troque a «Porta do sistema» no cadastro do servidor na Central"; fi)"; fails=1; fi
  done
  if [[ -n "${NQ_CENTRAL_URL:-}" ]]; then
    local c; c=$(http_code "${NQ_CENTRAL_URL%/}/healthz")
    if [[ "$c" == 200 ]]; then check ok "Central NQ" "alcançável"; else check fail "Central NQ" "${NQ_CENTRAL_URL} não respondeu ($c): sem ela a licença bloqueia o painel. Libere a saída deste servidor até a Central"; fails=1; fi
  fi
  local reg="${NQ_REG_HOST:-ghcr.io}" c2
  c2=$(http_code "https://$reg/v2/")
  if [[ "$c2" == 200 || "$c2" == 401 ]]; then check ok "Registro de imagens" "$reg"; else check warn "Registro de imagens" "$reg não respondeu ($c2): a imagem virá da Release do GitHub"; fi
  if command -v docker >/dev/null; then
    local dv; dv=$(docker version --format '{{.Server.Version}}' 2>/dev/null) || dv=""
    [[ "$dv" =~ ^[0-9]+ ]] || dv=0
    if (( ${dv%%.*} >= 20 )); then check ok Docker "$dv"; else check warn Docker "versão $dv (será atualizado/instalado)"; fi
  else
    local g; g=$(http_code https://get.docker.com)
    if [[ "$g" == 200 ]]; then check ok Docker "não instalado (será instalado)"; else check warn Docker "não instalado e get.docker.com sem resposta ($g): será usado o Docker do Debian/Ubuntu"; fi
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
  exec > >(tee -p -a "$UPD/estado/saida.log") 2>&1
  trap 'rc=$?; echo $rc >"$UPD/estado/resultado"; chmod 644 "$UPD/estado/resultado"' EXIT
}

# ---------------------------------------------------------------- etapas
# apt com espera pela trava (VM nova costuma estar se atualizando), conserto do dpkg e, se preciso, só IPv4
apt_run() {
  local i
  for i in 1 2 3; do
    if apt-get -o DPkg::Lock::Timeout=300 -o Acquire::Retries=2 "${APT4[@]}" "$@" >/tmp/qacs-apt.log 2>&1; then return 0; fi
    info "apt-get $1 falhou (tentativa $i de 3): $(grep -E '^E:' /tmp/qacs-apt.log | tail -1 || true)"
    dpkg --configure -a >/dev/null 2>&1 || true
    if (( i == 2 )); then APT4=(-o Acquire::ForceIPv4=true); fi
    if (( i < 3 )); then sleep 8; fi
  done
  return 1
}
docker_ok() { command -v docker >/dev/null && docker info >/dev/null 2>&1; }
# plano B do compose: o plugin direto do GitHub, conferido pelo sha256 publicado
compose_plugin() {
  if docker compose version >/dev/null 2>&1; then return 0; fi
  if [[ -n "$(apt-cache policy docker-compose-plugin 2>/dev/null | grep "Candidate: [0-9]" || true)" ]]; then apt_run install -y -qq docker-compose-plugin || true; fi
  if docker compose version >/dev/null 2>&1; then return 0; fi
  info "Baixando o docker compose direto do GitHub."
  local u=https://github.com/docker/compose/releases/download/v2.32.4/docker-compose-linux-x86_64 d=/usr/local/lib/docker/cli-plugins sum
  sum="$(curl "${CURL4[@]}" -fsSL --retry 3 --max-time 60 "$u.sha256" | awk '{print $1}')" || return 1
  curl "${CURL4[@]}" -fsSL --retry 3 --max-time 600 "$u" -o /tmp/qacs-compose || return 1
  echo "$sum  /tmp/qacs-compose" | sha256sum -c - >/dev/null 2>&1 || return 1
  mkdir -p "$d"; install -m 755 /tmp/qacs-compose "$d/docker-compose"; rm -f /tmp/qacs-compose
  docker compose version >/dev/null 2>&1
}
ensure_docker() {
  if ! command -v docker >/dev/null || ! command -v curl >/dev/null; then
    if command -v cloud-init >/dev/null && [[ "$(cloud-init status 2>/dev/null || true)" == *running* ]]; then
      info "A VM ainda está terminando a primeira inicialização: esperando (até 5 min)."; timeout 300 cloud-init status --wait >/dev/null 2>&1 || true
    fi
    if ! command -v curl >/dev/null; then
      apt_run update -qq || true
      apt_run install -y -qq ca-certificates curl || { err "Não consegui instalar o curl."; hint "$(cat /tmp/qacs-apt.log)" || help_ "o apt não funcionou neste servidor." "rode apt-get update no servidor, corrija o erro mostrado e tente de novo."; finish_fail; exit 1; }
    fi
  fi
  if ! command -v docker >/dev/null; then
    step "Instalando o Docker"
    STATE="O Docker pode ter ficado instalado pela metade; o QuasarACS ainda não foi instalado. Rodar Instalar de novo é seguro."
    if (( ${#APT4[@]} )); then echo 'Acquire::ForceIPv4 "true"; // QuasarACS: o IPv6 deste servidor não tinha saída' >/etc/apt/apt.conf.d/99quasaracs-ipv4; fi
    if curl "${CURL4[@]}" -fsSL --retry 3 --max-time 60 https://get.docker.com -o /tmp/qacs-get-docker.sh && sh /tmp/qacs-get-docker.sh >/tmp/qacs-docker-install.log 2>&1; then :
    else
      info "O instalador oficial do Docker falhou: usando o Docker do próprio sistema."
      dpkg --configure -a >/dev/null 2>&1 || true
      apt_run update -qq || true
      apt_run install -y -qq docker.io || true
    fi
    command -v docker >/dev/null || { err "Não consegui instalar o Docker, nem pelo instalador oficial nem pelo sistema."
      hint "$(cat /tmp/qacs-docker-install.log /tmp/qacs-apt.log 2>/dev/null)" || help_ "os repositórios de pacotes não responderam." "instale o Docker à mão (docs.docker.com/engine/install) e rode Instalar de novo."
      finish_fail; exit 1; }
  fi
  systemctl enable --now docker >/dev/null 2>&1 || true
  if ! docker_ok; then
    info "O Docker não respondeu: reiniciando o serviço."
    systemctl reset-failed docker >/dev/null 2>&1 || true; systemctl restart docker >/dev/null 2>&1 || true
    local i; for i in $(seq 1 15); do if docker_ok; then break; fi; sleep 2; done
  fi
  if ! docker_ok; then
    err "O serviço do Docker não sobe neste servidor."
    local j; j="$(journalctl -u docker -n 15 --no-pager 2>/dev/null || true)"; echo "$j"
    hint "$j" || help_ "o Docker está com defeito ou o servidor (LXC?) não permite containers." "corrija o que o registro acima mostra e rode de novo."
    finish_fail; exit 1
  fi
  compose_plugin || { err "Não consegui instalar o docker compose."; help_ "nem o apt nem o GitHub entregaram o plugin." "instale o pacote docker-compose-plugin e rode de novo."; finish_fail; exit 1; }
}

# ---- senhas e chaves: sem elas o banco existente não abre
env_ok() { local k; for k in POSTGRES_PASSWORD REDIS_PASSWORD QACS_SESSION_SECRET QACS_DATA_KEY; do if [[ -z "$(envget $k)" ]]; then return 1; fi; done; }
has_db() { docker volume inspect "${PROJECT}_pgdata" >/dev/null 2>&1; }
save_env() { if env_ok; then mkdir -p "${SAFE%/*}"; chmod 700 "${SAFE%/*}"; install -m 600 "$DIR/.env" "$SAFE.novo" && mv -f "$SAFE.novo" "$SAFE"; fi; }
# antes de confirmar que tudo subiu, só grava se ainda não houver cópia: um .env errado não pode estragar a cópia boa
save_env_first() { if [[ ! -s "$SAFE" ]] || ! has_db; then save_env; fi; }
# o banco recusou a senha do .env: volta a que funcionava (1 = não era esse o caso)
retry_saved_env() {
  local l old
  [[ -s "$SAFE" ]] || return 1
  old="$(sed -n 's/^POSTGRES_PASSWORD=//p' "$SAFE" | tail -1)"
  [[ -n "$old" && "$old" != "$(envget POSTGRES_PASSWORD)" ]] || return 1
  l="$(dc logs --tail 50 api cwmp worker postgres 2>&1 || true)"
  [[ "$l" == *"password authentication failed"* ]] || return 1
  info "O banco recusou a senha do .env: voltando a que funcionava (cópia de segurança)."
  cp -p "$DIR/.env" "$DIR/.env.danificado-$(date +%Y%m%d-%H%M%S)"
  local k; for k in POSTGRES_USER POSTGRES_DB POSTGRES_PASSWORD REDIS_PASSWORD QACS_SESSION_SECRET QACS_DATA_KEY; do envset "$k" "$(sed -n "s/^$k=//p" "$SAFE" | tail -1)"; done
}
restore_env() {
  if env_ok; then return 0; fi
  if ! has_db; then return 0; fi # instalação nova: as chaves serão geradas
  if [[ -s "$SAFE" ]]; then
    mkdir -p "$DIR"; chmod 700 "$DIR"
    if [[ -f "$DIR/.env" ]]; then mv "$DIR/.env" "$DIR/.env.danificado-$(date +%Y%m%d-%H%M%S)"; fi
    install -m 600 "$SAFE" "$DIR/.env"
    ok "O .env estava perdido ou incompleto: recuperado da cópia de segurança"
    return 0
  fi
  err "Há um banco do QuasarACS neste servidor, mas as senhas e chaves dele (.env) sumiram."
  help_ "a pasta $DIR foi apagada ou o .env foi alterado, e não há cópia em $SAFE." "devolva o .env original em $DIR/.env e rode de novo. Se os dados não importam, rode no servidor: quasaracs desinstalar --apagar-tudo, e instale do zero."
  copy_tools
  STATE="O banco continua guardado, sem alteração."
  finish_fail; exit 2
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
  copy_tools
}
copy_tools() { # comando quasaracs e cópia do instalador
  mkdir -p "$DIR"; chmod 700 "$DIR"
  sed "s|:-/opt/quasaracs}|:-$DIR}|" "$HERE/quasaracs-cli.sh" >/usr/local/bin/.quasaracs.novo
  chmod 755 /usr/local/bin/.quasaracs.novo; mv -f /usr/local/bin/.quasaracs.novo /usr/local/bin/quasaracs
  [[ -f "$HERE/VERSION" ]] && install -m 644 "$HERE/VERSION" "$DIR/VERSION.instalador" || true
  # cópia do instalador: diagnosticar, reparar e desinstalar funcionam mesmo sem a Central
  if [[ "$HERE" != "$DIR/instalador" ]]; then
    rm -rf "$DIR/instalador.novo"; mkdir -p "$DIR/instalador.novo"
    local f; for f in install.sh uninstall.sh quasaracs-cli.sh docker-compose.yml Caddyfile.tmpl VERSION; do if [[ -f "$HERE/$f" ]]; then cp "$HERE/$f" "$DIR/instalador.novo/"; fi; done
    rm -rf "$DIR/instalador"; mv "$DIR/instalador.novo" "$DIR/instalador"
  fi
}

pull_images() {
  step "Baixando as imagens"
  local reg="${NQ_REG_HOST:-${NQ_IMAGE%%/*}}" logged=0
  if [[ -n "${QACS_IMAGE_TAR:-}" ]]; then
    local loaded img
    loaded="$(docker load -i "$QACS_IMAGE_TAR" | sed -n 's/^Loaded image: //p' | head -1)"
    [[ -n "$loaded" ]] || { err "A imagem baixada está corrompida ou o disco encheu."; return 1; }
    [[ "$loaded" == "$NQ_IMAGE" ]] || { docker tag "$loaded" "$NQ_IMAGE" || return 1; docker rmi "$loaded" >/dev/null 2>&1 || true; }
    while read -r img; do # banco, fila e proxy: só se a versão nova trocou a imagem deles
      docker image inspect "$img" >/dev/null 2>&1 || docker pull -q "$img" || image_from_mirror "$img" || { err "Não consegui baixar $img."; return 1; }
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
  if (( rc == 0 )); then return 0; fi
  info "O registro não entregou as imagens: tentando os caminhos alternativos."
  local img
  while read -r img; do
    if docker image inspect "$img" >/dev/null 2>&1; then continue; fi
    if [[ "$img" == "$NQ_IMAGE" ]]; then image_from_release || rc=2; else image_from_mirror "$img" || rc=2; fi
  done < <(dc config --images | sort -u)
  if (( rc == 1 )); then ok "Imagens obtidas pelo caminho alternativo"; return 0; fi
  err "Não consegui baixar as imagens, nem pelo registro nem pelos caminhos alternativos."
  hint "$(cat /tmp/qacs-pull.log)" || help_ "a versão ainda está sendo gerada no GitHub (leva uns 3 minutos depois do push), a internet caiu, ou a imagem é privada e o token não tem read:packages." "espere alguns minutos, confira em github.com/${QACS_UPDATE_REPO:-Kallebe-Assis/ServerACS}/actions se a geração terminou e rode de novo."
  return 1
}
# plano B da nossa imagem: a mesma, anexada à Release, conferida pelo sha256 do GitHub
image_from_release() {
  local tag="${NQ_IMAGE##*:}" repo api url="" sum="" loaded
  [[ "$tag" =~ ^[0-9a-f]{7}$ ]] || return 1
  repo="$(envget QACS_UPDATE_REPO)"; repo="${repo:-Kallebe-Assis/ServerACS}"; api="$(envget QACS_GITHUB_API)"; api="${api:-https://api.github.com}"
  read -r sum url < <(curl "${CURL4[@]}" -fsSL --retry 3 --max-time 30 "$api/repos/$repo/releases/tags/build-$tag" 2>/dev/null \
    | awk -F'"' '$2=="digest"{d=$4} $2=="browser_download_url" && $4 ~ /-image\.tar\.gz$/ {print d, $4; exit}') || true
  if [[ "$sum" != sha256:* || -z "$url" ]]; then return 1; fi
  info "Baixando a imagem anexada à Release build-$tag."
  curl "${CURL4[@]}" -fsSL --retry 3 --max-time 1200 "$url" -o /tmp/qacs-image.tar.gz || return 1
  echo "${sum#sha256:}  /tmp/qacs-image.tar.gz" | sha256sum -c - >/dev/null 2>&1 || { info "O arquivo baixado não confere com o do GitHub: descartado."; rm -f /tmp/qacs-image.tar.gz; return 1; }
  loaded="$(docker load -i /tmp/qacs-image.tar.gz | sed -n 's/^Loaded image: //p' | head -1)" || true
  rm -f /tmp/qacs-image.tar.gz
  [[ -n "$loaded" ]] || return 1
  [[ "$loaded" == "$NQ_IMAGE" ]] || docker tag "$loaded" "$NQ_IMAGE"
}
# plano B do banco, da fila e do proxy: o espelho público do Docker Hub mantido pelo Google
image_from_mirror() {
  [[ "$1" != */* ]] || return 1
  info "Baixando $1 pelo espelho mirror.gcr.io."
  docker pull -q "mirror.gcr.io/library/$1" >/dev/null 2>&1 || return 1
  docker tag "mirror.gcr.io/library/$1" "$1"; docker rmi "mirror.gcr.io/library/$1" >/dev/null 2>&1 || true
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
    # senha recusada pelo banco também não se resolve esperando
    if (( i % 8 == 0 )) && [[ "$(dc logs --since 15s api cwmp worker 2>&1 || true)" == *"password authentication failed"* ]]; then why="O banco recusou a senha do .env"; break; fi
    sleep 2
  done
  err "$why. Últimas linhas:"
  explain_down
  return 1
}

# por que não está no ar: últimas linhas (sem senhas) + causa provável
explain_down() {
  local l st
  l="$(dc logs --tail 30 api cwmp worker postgres redis 2>&1 | sed -E 's/(PASSWORD|SECRET|KEY|TOKEN)=[^ ]+/\1=••••/g; s#://[^@ ]+@#://••••@#g' || true)"
  st="$(dc ps -aq 2>/dev/null | xargs -r docker inspect -f '{{.Name}} {{.State.Status}} saída={{.State.ExitCode}} memória_estourada={{.State.OOMKilled}} {{.State.Error}}' 2>/dev/null || true)"
  echo "$l" | tail -n 30; echo "$st"
  if [[ "$st" == *"memória_estourada=true"* ]]; then help_ "faltou memória para um dos containers." "aumente a memória da VM (mínimo 2 GB, recomendado 4 GB)."
  else hint "$l $st" || info "O que fazer: no servidor, rode quasaracs diagnostico; se só demorou a subir, quasaracs reparar resolve."; fi
}
up_once() { dc up -d --pull never --remove-orphans 2>&1 | tee /tmp/qacs-up.log; }
up_all() { up_once || { free_stuck_port && up_once; }; }
healthy_now() { curl -fsS --max-time 5 "http://127.0.0.1:$(envget QACS_PANEL_PORT)/api/health" >/dev/null 2>&1; }
db_up() { # banco no ar (sobe se estiver parado)
  local i
  if [[ -z "$(dc ps --status running -q postgres 2>/dev/null)" ]]; then info "O banco estava parado: ligando."; dc up -d --pull never postgres >/dev/null 2>&1 || return 1; fi
  for i in $(seq 1 30); do if dc exec -T postgres sh -c 'pg_isready -q -U "$POSTGRES_USER" -d "$POSTGRES_DB"' >/dev/null 2>&1; then return 0; fi; sleep 2; done
  return 1
}
backup_db() { # $1 = motivo
  local f
  f="$DIR/backups/quasaracs-$(date +%Y%m%d-%H%M%S)-$1.dump"
  dc exec -T postgres sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc --exclude-table-data=firmware_chunks' >"$f"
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
  # ao ligar o servidor: se uma atualização foi cortada (queda de energia), repara sozinho
  if ! command -v systemctl >/dev/null || [[ ! -d /run/systemd/system ]]; then
    echo "@reboot root sleep 60; QACS_DIR=$DIR /usr/local/bin/quasaracs ao-ligar >/dev/null 2>&1" >/etc/cron.d/quasaracs-ao-ligar
  else
    cat >/etc/systemd/system/quasaracs-ao-ligar.service <<UNIT
[Unit]
Description=QuasarACS - recupera uma atualização interrompida
After=docker.service network-online.target
Wants=network-online.target
[Service]
Type=oneshot
Environment=QACS_DIR=$DIR
Environment=HOME=/root
ExecStart=-/usr/local/bin/quasaracs ao-ligar
TimeoutStartSec=30min
[Install]
WantedBy=multi-user.target
UNIT
    systemctl daemon-reload
    systemctl enable quasaracs-ao-ligar.service >/dev/null 2>&1 || true
  fi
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
  run_checks || { err "Servidor incompatível: corrija os itens marcados como falha acima e rode Instalar de novo. Nada foi alterado."; exit 2; }
  [[ -n "${NQ_IMAGE:-}" ]] || { err "Sem imagem: cadastre «Imagem Docker privada» no projeto QuasarACS na Central (ou o campo image do nq-project.json). Nada foi alterado."; exit 1; }
  step "Preparando o sistema"
  ensure_docker
  guard_project
  restore_env
  local reinstall=0 good=0
  if env_ok && has_db; then reinstall=1; if healthy_now; then good=1; fi; fi
  if (( reinstall )); then
    STATE="Os dados estão guardados; rodar de novo é seguro."
    if [[ -f "$DIR/docker-compose.yml" ]]; then
      step "Backup do banco antes de reinstalar"
      if db_up && BACKUP_FILE="$(backup_db antes-de-reinstalar)"; then ok "Backup: $BACKUP_FILE"; else BACKUP_FILE=""; info "Backup não feito (o banco não respondeu); a reinstalação não apaga o banco."; fi
      if (( good )); then envset QACS_PREV_IMAGE "$(envget QACS_IMAGE)"; envset QACS_PREV_VERSION "$(envget QACS_VERSION)"; cp -f "$DIR/docker-compose.yml" "$DIR/docker-compose.yml.anterior"; ON_FAIL=rollback_update; fi
    fi
  else STATE="A instalação parou no meio. As senhas já geradas ficam em $DIR/.env; rodar Instalar de novo continua daqui."; fi
  write_env
  save_env_first
  copy_files
  pull_images || stop_fail
  step "Subindo os containers"
  up_all || { info "Falhou ao subir: tentando mais uma vez."; sleep 5; up_all; } || { err "Os containers não subiram."; hint "$(cat /tmp/qacs-up.log)" || explain_down; stop_fail; }
  if ! wait_health; then
    if (( good )); then stop_fail; fi
    retry_saved_env || true
    info "Recriando os containers para uma segunda tentativa."
    dc up -d --pull never --force-recreate
    wait_health || stop_fail
  fi
  ON_FAIL=""
  step "Finalizando"
  install_backup_timer
  install_update_agent
  close_state
  save_env
  if [[ "$(dc logs api 2>&1)" == *'licença: BLOQUEADA'* ]]; then info "A Central bloqueou a licença: o painel mostra a tela de bloqueio (as CPEs continuam atendidas)."; fi
  if (( reinstall )); then ok "Reinstalado — versão $(envget QACS_VERSION), com os dados mantidos."
  else ok "Instalação concluída — versão $(envget QACS_VERSION). Abra o painel para criar o primeiro administrador."; fi
}
# atualização interrompida (queda de energia, por exemplo) não pode deixar o painel travado em "atualizando"
interrupted() { [[ -f "$UPD/estado/inicio" && ! -f "$UPD/estado/resultado" ]]; }
close_state() {
  if interrupted; then echo "::error:: A atualização foi interrompida (queda de energia ou desligamento). O sistema foi recuperado na versão $(envget QACS_VERSION)." >>"$UPD/estado/saida.log"; echo 1 >"$UPD/estado/resultado"; chmod 644 "$UPD"/estado/*; fi
}

# troca o banco inteiro pelo do backup, numa transação só: se falhar, fica como estava
restore_db() { # $1 = arquivo .dump
  { echo 'SET client_min_messages=warning; DROP SCHEMA public CASCADE; CREATE SCHEMA public;'; dc exec -T postgres pg_restore --no-owner -f - <"$1" || echo 'SELECT backup_incompleto();'; } \
    | dc exec -T postgres sh -c 'psql -q -v ON_ERROR_STOP=1 --single-transaction -U "$POSTGRES_USER" -d "$POSTGRES_DB"' >/dev/null
}
rollback_update() {
  ON_FAIL=""
  step "Voltando para a versão anterior"
  local prev; prev="$(envget QACS_PREV_IMAGE)"
  [[ -n "$prev" ]] || { err "Sem versão anterior guardada. Rode: quasaracs reparar"; return; }
  envset QACS_IMAGE "$prev"; envset QACS_VERSION "$(envget QACS_PREV_VERSION)"
  [[ -f "$DIR/docker-compose.yml.anterior" ]] && cp -f "$DIR/docker-compose.yml.anterior" "$DIR/docker-compose.yml"
  up_all || true
  if ! wait_health; then
    if [[ -n "${BACKUP_FILE:-}" ]]; then
      info "A versão anterior não subiu com o banco migrado: restaurando o backup $BACKUP_FILE"
      dc stop cwmp api worker || true
      db_up && restore_db "$BACKUP_FILE" || info "O backup não pôde ser restaurado; o banco ficou como estava."
      up_all || true
    fi
    if ! wait_health; then
      STATE="FORA DO AR. O banco está guardado${BACKUP_FILE:+ e o backup está em $BACKUP_FILE}."
      step "Conclusão"
      err "Nem a versão nova nem a anterior subiram. No servidor, rode: quasaracs diagnostico (mostra a causa) e depois quasaracs reparar."
      return
    fi
  fi
  save_env
  STATE="No ar, na versão $(envget QACS_VERSION), com os dados mantidos."
  step "Conclusão"
  err "A operação falhou e o sistema voltou para $(envget QACS_VERSION). O motivo está nas etapas acima; depois de corrigir, tente de novo."
}

do_update() {
  [[ -n "${NQ_IMAGE:-}" ]] || { err "Sem imagem (NQ_IMAGE). Nada foi alterado."; exit 1; }
  ensure_docker
  guard_project
  restore_env
  if ! env_ok; then err "QuasarACS não está instalado em $DIR. Use Instalar. Nada foi alterado."; exit 1; fi
  if [[ ! -f "$DIR/docker-compose.yml" ]]; then info "O docker-compose.yml tinha sumido: recolocado."; install -m 644 "$HERE/docker-compose.yml" "$DIR/docker-compose.yml"; fi
  local from; from="$(envget QACS_VERSION)"
  state_begin
  step "Atualizando de ${from:-?} para $PKG_VERSION"
  [[ -z "${NQ_PROJECT_VERSION:-}" || "$NQ_PROJECT_VERSION" == "$PKG_VERSION" ]] || info "Na Central esta versão é a $NQ_PROJECT_VERSION."
  local free_gb; free_gb=$(df -BG --output=avail /var/lib/docker 2>/dev/null | tail -1 | tr -dc 0-9)
  if (( ${free_gb:-0} < 3 )); then
    info "Pouco espaço em disco (${free_gb:-0} GB): apagando imagens antigas do QuasarACS."; clean_images
    free_gb=$(df -BG --output=avail /var/lib/docker 2>/dev/null | tail -1 | tr -dc 0-9)
    if (( ${free_gb:-0} < 1 )); then err "Sem espaço em disco para atualizar (menos de 1 GB livre)."; help_ "o disco do servidor encheu." "libere espaço (df -h; docker system df) ou aumente o disco da VM e atualize de novo."; info "Situação do servidor: continua na versão $from; nada foi alterado."; exit 1; fi
  fi
  step "Backup do banco antes de atualizar"
  STATE="Continua na versão ${from:-?}; nada foi alterado."
  db_up || info "O banco demorou a responder."
  BACKUP_FILE="$(backup_db "antes-de-$PKG_VERSION")" || { sleep 5; BACKUP_FILE="$(backup_db "antes-de-$PKG_VERSION")"; } || {
    err "O backup do banco falhou duas vezes: atualização cancelada."; hint "$(dc logs --tail 20 postgres 2>&1; df -h "$DIR" | awk 'NR==2 && $4=="0"{print "No space left on device"}')" || help_ "o banco não respondeu." "rode quasaracs diagnostico no servidor e tente de novo."
    finish_fail; exit 1; }
  ok "Backup: $BACKUP_FILE"
  envset QACS_PREV_IMAGE "$(envget QACS_IMAGE)"; envset QACS_PREV_VERSION "$from"
  cp -f "$DIR/docker-compose.yml" "$DIR/docker-compose.yml.anterior"
  ON_FAIL=rollback_update
  write_env
  save_env_first
  copy_files
  dc config -q
  pull_images cwmp api worker || stop_fail
  step "Trocando os containers"
  up_all || { err "Os containers novos não subiram."; hint "$(cat /tmp/qacs-up.log)" || true; stop_fail; }
  wait_health || stop_fail
  ON_FAIL=""
  step "Finalizando"
  save_env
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

do_diagnose() {
  step "Servidor e rede"
  run_checks || true
  step "QuasarACS"
  if ! env_ok; then
    if docker_ok && has_db; then err "O .env sumiu ou está incompleto, mas o banco existe."; if [[ -s "$SAFE" ]]; then info "O que fazer: rode quasaracs reparar (há uma cópia das senhas)."; else info "O que fazer: devolva o .env original em $DIR/.env."; fi
    else info "Não instalado em $DIR."; fi
    return 0
  fi
  if ! docker_ok; then err "O Docker não está respondendo."; hint "Cannot connect to the Docker daemon"; return 0; fi
  echo "Versão $(envget QACS_VERSION) · anterior $(envget QACS_PREV_VERSION) · faixa $(envget QACS_TIER) CPEs"
  dc ps -a --format 'table {{.Service}}\t{{.Status}}'
  echo "Último backup: $(ls -1t "$DIR"/backups/*.dump 2>/dev/null | head -1 || true)"
  if healthy_now && dc exec -T cwmp quasaracs healthcheck >/dev/null 2>&1 && [[ -n "$(dc ps --status running -q worker 2>/dev/null)" ]]; then ok "Painel, porta das CPEs e gravação funcionando"
  else err "O QuasarACS não está respondendo por completo."; explain_down; info "Para tentar recuperar sozinho: quasaracs reparar"; fi
}

# depois de uma queda, o Docker pode achar que a porta ainda é de um container que não existe mais
free_stuck_port() {
  grep -q 'port is already allocated' /tmp/qacs-up.log || return 1
  if [[ -n "$(docker ps -q | grep -vxF "$(docker ps -q --filter "label=com.docker.compose.project=$PROJECT")" || true)" ]]; then return 1; fi # há containers de outros: não mexe
  info "O Docker ficou com a porta presa: reiniciando o serviço."
  dc rm -sf cwmp api worker >/dev/null 2>&1 || true
  systemctl restart docker || return 1
  local i; for i in $(seq 1 15); do if docker_ok; then return 0; fi; sleep 2; done
  return 1
}
repair_back() { rollback_update; if healthy_now; then close_state; fi; }
do_repair() {
  step "Conferindo o que falta"
  net_checks || info "Sem internet: usando só o que já está no servidor."
  ensure_docker
  guard_project
  restore_env
  if ! env_ok; then err "Não há instalação para reparar em $DIR. Use Instalar."; exit 1; fi
  STATE="Os dados estão guardados; nada foi apagado."
  local alvo; alvo="$(cat "$UPD/estado/alvo" 2>/dev/null || true)"
  if interrupted && [[ -n "$alvo" && "$alvo" == "$(envget QACS_VERSION)" ]]; then # cortada já na versão nova: se ela não subir, volta
    ON_FAIL=repair_back; BACKUP_FILE="$(ls -1t "$DIR"/backups/*-antes-de-"$alvo".dump 2>/dev/null | head -1 || true)"
  fi
  NQ_IMAGE="$(envget QACS_IMAGE)"
  if [[ ! -f "$DIR/docker-compose.yml" ]]; then install -m 644 "$HERE/docker-compose.yml" "$DIR/docker-compose.yml"; ok "docker-compose.yml recolocado"; fi
  ( umask 022; update_dirs )
  local img; while read -r img; do if ! docker image inspect "$img" >/dev/null 2>&1; then info "Falta a imagem $img."; pull_images || stop_fail; break; fi; done < <(dc config --images | sort -u)
  step "Subindo os containers"
  # cwmp, api e worker não guardam dados: se não estão bem, saem inteiros (uma queda pode deixá-los pela metade)
  if ! healthy_now || interrupted; then dc rm -sf cwmp api worker >/dev/null 2>&1 || true; fi
  up_all || info "Falhou ao subir: recriando."
  if ! wait_health; then
    retry_saved_env || true
    info "Recriando os containers."
    dc up -d --pull never --force-recreate || true
    wait_health || stop_fail
  fi
  step "Finalizando"
  save_env; install_backup_timer; install_update_agent; close_state
  ok "Reparado — versão $(envget QACS_VERSION) no ar, com os dados mantidos."
}

if [[ "$ACTION" == diagnose ]]; then do_diagnose; exit 0; fi
LOCKDIR=/run/lock; [[ -w "$LOCKDIR" ]] || LOCKDIR=/tmp
exec 9>"$LOCKDIR/$PROJECT.lock"
flock -n 9 || { info "Outra operação do QuasarACS está rodando: esperando terminar (até 10 min)."; flock -w 600 9; } || { err "Outra operação do QuasarACS continua rodando neste servidor. Espere terminar e tente de novo. Nada foi alterado."; exit 1; }

case "$ACTION" in
  check)   step "Verificando a compatibilidade"; if run_checks; then ok "Servidor compatível"; else err "Servidor incompatível"; exit 2; fi ;;
  install) do_install ;;
  update)  do_update ;;
  status)  do_status ;;
  repair)  do_repair ;;
  restart) step "Reiniciando"; STATE="Os dados estão guardados."; dc restart; wait_health || stop_fail ;;
esac

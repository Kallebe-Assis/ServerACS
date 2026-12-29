#!/usr/bin/env bash
# Comando de manutenção no servidor: /usr/local/bin/quasaracs
set -euo pipefail
DIR="${QACS_DIR:-/opt/quasaracs}"
# estas três funcionam mesmo com a instalação danificada: usam a cópia do instalador que fica no servidor
if [[ "${1:-}" == ao-ligar ]]; then # chamado pelo servidor ao iniciar
  E="$DIR/atualizacao/estado"; [[ -f "$E/inicio" && ! -f "$E/resultado" ]] || exit 0
  set -- reparar
fi
case "${1:-}" in
  diagnostico|reparar|desinstalar)
    [[ $(id -u) -eq 0 ]] || { echo "Rode como root."; exit 1; }
    [[ -f "$DIR/instalador/install.sh" ]] || { echo "A cópia do instalador não está em $DIR/instalador. Use Reinstalar na Central (os dados são mantidos)."; exit 1; }
    # roda de uma cópia temporária: reparar e desinstalar trocam ou apagam a pasta original
    T="$(mktemp -d /tmp/quasaracs-inst.XXXXXX)"; trap 'rm -rf "$T"' EXIT; cp -R "$DIR/instalador/." "$T/"
    export NQ_DIR="$DIR"; A="$1"; shift
    case "$A" in
      diagnostico) bash "$T/install.sh" diagnose ;;
      reparar)     bash "$T/install.sh" repair ;;
      desinstalar) bash "$T/uninstall.sh" "$@" ;;
    esac
    exit $? ;;
esac
[[ -f "$DIR/.env" ]] || { echo "QuasarACS não encontrado em $DIR (defina QACS_DIR). Se ele estava instalado: quasaracs reparar"; exit 1; }
dc() { docker compose --project-directory "$DIR" -f "$DIR/docker-compose.yml" --env-file "$DIR/.env" "$@"; }
envget() { grep -E "^$1=" "$DIR/.env" | tail -1 | cut -d= -f2-; }

# troca o banco inteiro pelo do backup, numa transação só: se falhar, fica como estava
restore_db() { # $1 = arquivo .dump
  { echo 'SET client_min_messages=warning; DROP SCHEMA public CASCADE; CREATE SCHEMA public;'; dc exec -T postgres pg_restore --no-owner -f - <"$1" || echo 'SELECT backup_incompleto();'; } \
    | dc exec -T postgres sh -c 'psql -q -v ON_ERROR_STOP=1 --single-transaction -U "$POSTGRES_USER" -d "$POSTGRES_DB"' >/dev/null
}
backup_db() { # $1 = arquivo, $2 = opções do pg_dump; só fica no disco se estiver inteiro
  if dc exec -T -e EXTRA="${2:-}" postgres sh -c 'pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc $EXTRA' >"$1" && dc exec -T postgres pg_restore -l <"$1" >/dev/null 2>&1; then chmod 600 "$1"; echo "Backup: $1"; return 0; fi
  rm -f "$1"; echo "::error:: O backup falhou e o arquivo incompleto foi apagado."
  echo "::info:: O que fazer: confira o espaço (df -h $DIR) e rode quasaracs diagnostico. Os backups anteriores continuam em $DIR/backups."
  return 1
}
restaurar() {
  local f="${1:-}" i url
  [[ -f "$f" ]] || { echo "uso: quasaracs restaurar ARQUIVO.dump   (lista: quasaracs backups)"; exit 1; }
  url="http://127.0.0.1:$(envget QACS_PANEL_PORT)/api/health"
  dc exec -T postgres pg_restore -l <"$f" >/dev/null 2>&1 || { echo "::error:: $f não é um backup válido, ou o banco está parado. Nada foi alterado."; echo "::info:: O que fazer: escolha outro (quasaracs backups) ou rode quasaracs reparar."; exit 1; }
  echo "::step:: Guardando o banco atual"
  backup_db "$DIR/backups/quasaracs-$(date +%Y%m%d-%H%M%S)-antes-de-restaurar.dump" || { echo "::info:: Restauração cancelada; nada foi alterado."; exit 1; }
  echo "::step:: Restaurando $f"
  dc stop cwmp api worker >/dev/null 2>&1
  if restore_db "$f"; then i=0; else i=1; echo "::error:: A restauração falhou e foi desfeita: o banco continua como estava antes."; fi
  dc up -d --pull never >/dev/null 2>&1 || true
  for _ in $(seq 1 60); do if curl -fsS --max-time 3 "$url" >/dev/null 2>&1; then
    (( i )) || echo "::ok:: Banco restaurado e sistema no ar."; exit "$i"; fi; sleep 2; done
  echo "::error:: O sistema não voltou a responder. Rode: quasaracs diagnostico. Para desfazer: quasaracs restaurar com o arquivo antes-de-restaurar."; exit 1
}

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
        echo "::error:: $(sed -n 's/^erro: //p' "$W/erro" | head -1 | grep . || echo 'Não consegui baixar a versão.')"; echo "::info:: O que fazer: confira a internet do servidor e o token (se o repositório for privado) e tente de novo. A Central também pode atualizar."; echo "::info:: Situação do servidor: continua na mesma versão; nada foi alterado."; rc=1
      else
        echo "::ok:: Versão $(sed -n 's/^version=//p' "$W/versao") baixada e conferida"
        mkdir "$W/pkg"; tar -xzf "$W/installer.tar.gz" -C "$W/pkg" --strip-components=1 || { echo "::error:: Não consegui abrir o pacote baixado (disco cheio?). Nada foi alterado."; rc=1; }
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
           backup_db "$f" "$extra" || exit 1
           ls -1t "$DIR"/backups/*-diario.dump 2>/dev/null | tail -n +8 | xargs -r rm -f
           # envia para o S3 (se ligado no painel); falha no envio não apaga o backup local
           dc exec -T api quasaracs backup-upload "$(basename "$f")" <"$f" || echo "Envio para o S3 não feito (veja Configurações → Backup)." ;;
  backup-upload) [[ -f "${2:-}" ]] || { echo "uso: quasaracs backup-upload ARQUIVO.dump"; exit 1; }
           dc exec -T api quasaracs backup-upload "$(basename "$2")" <"$2" ;;
  restaurar) restaurar "${2:-}" ;;
  backups) ls -lh "$DIR/backups" ;;
  reset-password) [[ -n "${2:-}" ]] || { echo "uso: quasaracs reset-password EMAIL"; exit 1; }; dc exec api quasaracs reset-password "$2" ;;
  version) dc exec api quasaracs version ;;
  *) echo "uso: quasaracs status|diagnostico|reparar|logs [serviço]|restart|backup|backup-upload ARQUIVO|backups|restaurar ARQUIVO|reset-password EMAIL|version|desinstalar [--apagar-tudo]"; exit 1 ;;
esac

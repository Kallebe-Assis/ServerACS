#!/usr/bin/env bash
# Para e remove os containers. Os dados ficam; REMOVER_DADOS=1 apaga também banco, .env e backups.
if [[ "${REMOVER_DADOS:-0}" == 1 ]]; then set -- --apagar-tudo; fi
exec bash "$(dirname "${BASH_SOURCE[0]}")/uninstall.sh" "$@"

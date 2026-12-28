#!/usr/bin/env bash
# Atualiza para o commit clonado, mantendo banco e .env (ver instalar.sh). Volta sozinho se a versão nova não subir.
exec bash "$(dirname "${BASH_SOURCE[0]}")/instalar.sh" update

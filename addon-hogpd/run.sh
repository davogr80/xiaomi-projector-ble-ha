#!/usr/bin/with-contenv bashio
# shellcheck shell=bash
#
# Arranque del add-on (s6-overlay). El binario es el proceso principal del
# contenedor. NO activa --commission salvo que options.commission sea true:
# la ventana de alta es siempre explícita y nunca borra vínculos.
set -e

PEER="$(bashio::config 'peer')"
API="$(bashio::config 'api')"
TOKEN="$(bashio::config 'token')"
COMMISSION="$(bashio::config 'commission')"
WINDOW="$(bashio::config 'commission_window')"

if [ -z "${PEER}" ]; then
    bashio::exit.nok "options.peer está vacío: define la MAC del proyector (XIAOMI_BLE_PEER)"
fi

export XIAOMI_BLE_PEER="${PEER}"
if [ -n "${TOKEN}" ]; then
    export HOGPD_TOKEN="${TOKEN}"
fi

ARGS=(--mode daemon --api "${API}")
if bashio::var.true "${COMMISSION}"; then
    ARGS+=(--commission --commission-window "${WINDOW}m" --passkey-fifo /run/hogpd-passkey.fifo)
    bashio::log.warning "HOGPD_COMMISSION habilitado por options: ventana explícita de ${WINDOW} min"
fi

bashio::log.warning "HOGPD 0.2.0 PROVISIONAL: add-on sin validar en campo (ver addon-hogpd/README.md)"
exec /usr/bin/hogpd "${ARGS[@]}"

#!/command/with-contenv bashio
# shellcheck shell=bash
#
# s6 supervisa el daemon en primer plano. El alta requiere habilitación explícita.
set -e

bashio::config.require 'peer' 'Define la MAC del proyector (XIAOMI_BLE_PEER)'
XIAOMI_BLE_PEER="$(bashio::config 'peer')"
export XIAOMI_BLE_PEER
API="$(bashio::config 'api')"

unset HOGPD_TOKEN
if bashio::config.has_value 'token'; then
    HOGPD_TOKEN="$(bashio::config 'token')"
    export HOGPD_TOKEN
fi

set -- --mode daemon --ha-addon --api "${API}"
if bashio::config.true 'commission'; then
    WINDOW="$(bashio::config 'commission_window')"
    PAIRING_METHOD="$(bashio::config 'pairing_method')"
    set -- "$@" --commission --pairing-method="${PAIRING_METHOD:-passkey}" --commission-window "${WINDOW}m" --passkey-fifo /run/hogpd-passkey.fifo
    if [ "$PAIRING_METHOD" = "adb" ]; then
        ADB_TARGET="$(bashio::config 'adb_target')"
        umask 077
        mkdir -p /data/.android
        chmod 0700 /data/.android
        export HOME=/data
        set -- "$@" --adb-target="${ADB_TARGET}"
    fi
    bashio::log.warning "HOGPD_COMMISSION habilitado por options: ventana explícita de ${WINDOW} min"
fi

bashio::log.warning "HOGPD PROVISIONAL: add-on sin validar en campo (ver addon-hogpd/README.md)"
exec /usr/bin/hogpd "$@"

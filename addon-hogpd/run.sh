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

set -- --mode daemon --ha-addon --api "${API}" --passkey-fifo /run/hogpd-passkey.fifo
if bashio::config.has_value 'adb_target'; then
    ADB_TARGET="$(bashio::config 'adb_target')"
    umask 077
    mkdir -p /data/.android
    chmod 0700 /data/.android
    export HOME=/data
    set -- "$@" --adb-target="${ADB_TARGET}"
    # Arranca el servidor adb local (127.0.0.1:5037) una sola vez, desacoplado
    # de cualquier timeout del daemon. Sin esto, cada invocación de `adb`
    # intenta levantar el servidor de cero ("daemon not running; starting
    # now"), y el deadline con el que el daemon mata al cliente adb mataba
    # también al servidor recién arrancado antes de que terminara de
    # independizarse (verificado en campo 2026-11-29: casi todas las
    # llamadas con el servidor ya corriendo fallaban igual por este motivo).
    adb start-server || bashio::log.warning "adb start-server falló; las reconexiones ADB pueden seguir pagando el coste de arranque del servidor"
fi
if bashio::config.true 'commission'; then
    WINDOW="$(bashio::config 'commission_window')"
    PAIRING_METHOD="$(bashio::config 'pairing_method')"
    set -- "$@" --commission --pairing-method="${PAIRING_METHOD:-passkey}" --commission-window "${WINDOW}m"
    bashio::log.warning "HOGPD_COMMISSION habilitado por options: ventana explícita de ${WINDOW} min"
fi

bashio::log.warning "HOGPD PROVISIONAL: add-on sin validar en campo (ver addon-hogpd/README.md)"
exec /usr/bin/hogpd "$@"

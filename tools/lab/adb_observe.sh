#!/bin/sh
# Arnés de LABORATORIO. No lo importa ni lo ejecuta el daemon, la API ni una
# futura integración de HA. Solo lectura: no inyecta teclas, no enciende, no
# apaga, no resetea Bluetooth y no borra vínculos.
#
# Uso: ./adb_observe.sh [host:puerto]
set -u
ADB="${ADB:-adb}"
DEV="${1:-192.0.2.99:5555}"
MASK='s/([0-9A-Fa-f]{2}[:-]){5}[0-9A-Fa-f]{2}/<MAC>/g'

"$ADB" connect "$DEV" >/dev/null 2>&1 || true
echo "== HID input devices (estado; 2=conectado, 0=desconectado) =="
"$ADB" shell dumpsys bluetooth_manager 2>/dev/null \
  | sed -E "$MASK" \
  | sed -n '/Profile: HidService/,/Profile:/p'
echo "== Eventos ACL/BOND recientes =="
"$ADB" logcat -d -b all -v threadtime 2>/dev/null \
  | sed -E "$MASK" \
  | grep -iE "ACL_CONNECTED|ACL_DISCONNECTED|BOND_STATE_CHANGED|hid-generic|uhid" \
  | tail -20

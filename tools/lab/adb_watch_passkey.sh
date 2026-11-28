#!/bin/sh
# Arnés de laboratorio de solo lectura para un proyector ya conectado por ADB.
set -u

if [ "$#" -ne 1 ] || [ -z "$1" ]; then
  printf 'Uso: %s <serial-adb-o-host:puerto>\n' "$0" >&2
  exit 2
fi

ADB="${ADB:-adb}"
MASK='s/([0-9A-Fa-f]{2}[:-]){5}[0-9A-Fa-f]{2}/<MAC>/g'
EVENTS='BondStateMachine|bondStateChangeCallback|BOND_STATE_CHANGED|PAIRING_REQUEST|onPairingRequest|passkey|RequestConfirmation|pinRequestCallback|(^|[^[:alnum:]])SSP([^[:alnum:]]|$)|HidHostService|hid-generic|uhid'

# GNU sed usa -u y BSD sed usa -l para emitir cada línea al recibirla.
if sed -u '' </dev/null 2>/dev/null; then
  SED_LINE=-u
else
  SED_LINE=-l
fi

"$ADB" -s "$1" logcat -b all -v threadtime -T 1 \
  | grep --line-buffered -iE "$EVENTS" \
  | sed "$SED_LINE" -E "$MASK"

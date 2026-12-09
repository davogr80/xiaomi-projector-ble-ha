#!/bin/sh
# One-shot host-HCI wake. Always restore the controller, Bluetooth and hogpd.

HOGPD_SLUG="a8434a44_hogpd"
SUPERVISOR_TOKEN="${SUPERVISOR_TOKEN:-${HASSIO_TOKEN:-}}"
SUPERVISOR_URL="${SUPERVISOR_URL:-http://172.30.32.2}"
OPTIONS_REMOTE_MAC=""
OPTIONS_ORIGINAL_MAC=""
if [ -r /data/options.json ]; then
  OPTIONS_REMOTE_MAC=$(jq -r '.remote_mac // empty' /data/options.json 2>/dev/null || true)
  OPTIONS_ORIGINAL_MAC=$(jq -r '.original_mac // empty' /data/options.json 2>/dev/null || true)
fi
OPTIONS_DEV_IDX=""
if [ -r /data/options.json ]; then
  OPTIONS_DEV_IDX=$(jq -r '.dev_idx // "" | tostring' /data/options.json 2>/dev/null || true)
fi
DEV_IDX="${XIAOMI_WAKE_DEV_IDX:-$OPTIONS_DEV_IDX}"
export XIAOMI_WAKE_DEV_IDX="$DEV_IDX"
ORIGINAL_MAC="${XIAOMI_WAKE_ORIGINAL_MAC:-$OPTIONS_ORIGINAL_MAC}"
REMOTE_MAC="${XIAOMI_WAKE_REMOTE_MAC:-$OPTIONS_REMOTE_MAC}"
if [ -z "$ORIGINAL_MAC" ] || [ -z "$REMOTE_MAC" ]; then
  echo "ERROR Bluetooth address options are not configured"
  exit 1
fi
export XIAOMI_WAKE_ORIGINAL_MAC="$ORIGINAL_MAC"
export XIAOMI_WAKE_REMOTE_MAC="$REMOTE_MAC"
HOGPD_STOPPED=0
BT_STOPPED=0
HCI_DOWN=0

supervisor_post() {
  curl -sS --connect-timeout 3 --max-time 15 -o /dev/null -w '%{http_code}' \
    -X POST -H "Authorization: Bearer ${SUPERVISOR_TOKEN}" \
    "${SUPERVISOR_URL}/addons/${HOGPD_SLUG}/$1"
}

cleanup() {
  rc=$?
  trap - EXIT INT TERM
  set +e
  cleanup_failed=0
  if [ "$HOGPD_STOPPED" -eq 1 ]; then
    # Restore the factory address while HCI USER channel can still bind (adapter down).
    if [ "$HCI_DOWN" -eq 1 ]; then
      if ! /wake restore; then
        echo "HCI_ADDRESS_RESTORE_RETRY"
        hciconfig hci0 down >/dev/null 2>&1 || true
        sleep 1
        /wake restore || cleanup_failed=1
      fi
    fi

    if ! hciconfig hci0 up >/dev/null 2>&1; then
      echo "ERROR HCI_UP_FAILED"
      cleanup_failed=1
    fi

    if [ "$BT_STOPPED" -eq 1 ]; then
      if dbus-send --system --print-reply --dest=org.freedesktop.systemd1 \
        /org/freedesktop/systemd1 org.freedesktop.systemd1.Manager.StartUnit \
        string:"bluetooth.service" string:"replace" >/dev/null 2>&1; then
        sleep 2
        echo "BLUETOOTH_RESTART=scheduled"
      else
        echo "ERROR BLUETOOTH_RESTART_FAILED"
        cleanup_failed=1
      fi
    fi

    current_addr=$(hciconfig hci0 2>/dev/null | awk '/BD Address:/ {print $3}')
    if [ "$current_addr" = "$ORIGINAL_MAC" ]; then
      echo "HCI_ADDRESS_RESTORED"
    else
      echo "ERROR HCI_ADDRESS_MISMATCH actual=${current_addr:-unknown}"
      cleanup_failed=1
    fi

    status=$(supervisor_post start 2>/dev/null)
    echo "HOGPD_RESTART_HTTP=${status:-000}"
    if [ "$status" != 200 ]; then
      cleanup_failed=1
    fi
  fi

  if [ "$cleanup_failed" -eq 1 ] && [ "$rc" -eq 0 ]; then
    rc=1
  fi
  echo "XIAOMI_WAKE_CLEANUP exit=${rc}"
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

echo "XIAOMI_WAKE_START"
if [ -z "${SUPERVISOR_TOKEN:-}" ]; then
  echo "ERROR missing Supervisor token"
  exit 1
fi

status=$(supervisor_post stop) || status=000
echo "HOGPD_STOP_HTTP=${status}"
if [ "$status" != 200 ]; then
  echo "ERROR could not stop hogpd; refusing to access HCI"
  exit 1
fi
HOGPD_STOPPED=1
sleep 3

# BlueZ must release hci0, then the adapter itself must be down before USER channel bind.
if ! dbus-send --system --print-reply --dest=org.freedesktop.systemd1 \
  /org/freedesktop/systemd1 org.freedesktop.systemd1.Manager.StopUnit \
  string:"bluetooth.service" string:"replace" >/dev/null 2>&1; then
  echo "ERROR BLUETOOTH_STOP_FAILED"
  exit 1
fi
BT_STOPPED=1
sleep 2
if ! hciconfig hci0 down; then
  echo "ERROR could not bring hci0 down"
  exit 1
fi
HCI_DOWN=1
sleep 1

/wake
WAKE_STATUS=$?
echo "WAKE_EXIT=${WAKE_STATUS}"
exit "$WAKE_STATUS"

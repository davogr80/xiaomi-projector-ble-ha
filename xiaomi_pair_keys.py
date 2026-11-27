#!/usr/bin/env python3
"""Alta de la Pi como segundo mando + apagado BLE en un único proceso persistente.

- Borra solo la entrada obsoleta del Xiaomi en la Pi (nunca el mando original).
- Abre «Añadir mando» en el Xiaomi y lee el PIN de su pantalla por ADB:
  el PIN vive solo en memoria, no se imprime ni se guarda.
- El agente de la Pi mantiene HID+DIS vivos mientras Android abre el mando y
  lee el PnP ID; tras la suscripción HOGP envía Power (pulsar y soltar).
"""
import re
import shlex
import subprocess as sp
import sys
import threading
import time
from pathlib import Path

import xiaomi_att_host_trial as lab
from xiaomi_pair_local import screen_pin, android_bond
from artifact_check import agent_path, artifact_line, require_artifact

DIR = Path(__file__).resolve().parent
BINARY = agent_path(DIR)
RUN = '''set -eu
p=$1
peer=$2
trap 'bluetoothctl pairable off >/dev/null; rm -f -- "$p"' EXIT
export XIAOMI_BLE_PEER=$peer
"$p" --check-host
if bluetoothctl devices Paired | grep -Fqi "Device $peer "; then
  bluetoothctl remove "$peer" >/dev/null
  if bluetoothctl devices Paired | grep -Fqi "Device $peer "; then exit 13; fi
  printf 'STALE_PI_BOND_REMOVED\\n'
fi
bluetoothctl pairable on >/dev/null
rc=0
timeout -k 3s 165s "$p" --mode pair-keys || rc=$?
bluetoothctl pairable off >/dev/null
exit "$rc"
'''
SHOW = ('AGENT', 'HOST_MGMT', 'HCI_MONITOR', 'Anuncio', 'LOCAL_PASSKEY', 'STALE_PI',
        'PNP_READ', 'HOGP_SUBSCRIBED', 'KEYS_', 'KEY_SENT', 'KEY_EMIT', 'panic', 'LINK ', 'ALREADY')


def say(s):
    print(time.strftime('%H:%M:%S'), s, flush=True)


def power():
    out = lab.run([*lab.ADB, 'shell', 'dumpsys', 'power'], timeout=5).stdout
    m = re.search(rb'mWakefulness=(\w+)', out)
    return m[1].decode() if m else 'unknown'


def hid_info(since):
    out = lab.run([*lab.ADB, 'logcat', '-d', '-v', 'threadtime', '-t', since], timeout=20).stdout.decode(errors='replace')
    keep = []
    for line in out.splitlines():
        if re.search(r'hid_info_callback|dis_gatt_c_read_dis_value_cmpl|xiaomi_rc_record_valid|virtual_unplug|btif_hh_remove_device', line):
            keep.append(line[:18] + ' ' + line[line.find(': ') + 2:].strip())
    return keep


def main():
    details = require_artifact(BINARY)
    say(artifact_line(details))
    lab.preflight(BINARY)
    if power() != 'Awake':
        raise RuntimeError('El proyector no está despierto.')
    since = lab.run([*lab.ADB, 'shell', 'date', '+%m-%d_%H:%M:%S'], check=True).stdout.decode().strip().replace('_', ' ') + '.000'
    temporary = ''
    proc = None
    emitted = subscribed = False
    key_events = []
    sent = []
    watch = None
    try:
        lab.run([*lab.ADDON, 'ha os import'], timeout=12, check=True)
        for _ in range(12):
            if lab.port_open():
                break
            time.sleep(0.5)
        else:
            raise RuntimeError('SSH temporal no abrió.')
        res = lab.run([*lab.TEMP, lab.REMOTE], timeout=15, check=True, input=BINARY.read_bytes())
        temporary = res.stdout.decode('ascii').strip()
        if not re.fullmatch(r'/tmp/xiaomi-local-pair\.[a-zA-Z0-9]{6}', temporary):
            temporary = ''
            raise RuntimeError('Ruta temporal inesperada.')
        opened = lab.run([*lab.ADB, 'shell', 'am', 'start', '-W', '-a', 'com.xiaomi.mitv.settings.ADD_REMOTE'], check=True).stdout
        if b'AddRemoteActivity' not in opened:
            raise RuntimeError('No se abrió «Añadir mando».')
        say('XIAOMI_ASSISTANT_OPEN')
        watch = sp.Popen([*lab.ADB, 'shell', 'getevent', '-lt'], stdin=sp.DEVNULL,
                         stdout=sp.PIPE, stderr=sp.DEVNULL)
        threading.Thread(target=lambda: [key_events.append(r.decode(errors='replace').strip())
                                          for r in watch.stdout if 'EV_KEY' in r.decode(errors='replace')],
                          daemon=True).start()
        proc = sp.Popen([*lab.TEMP, 'sh -c ' + shlex.join([RUN, 'trial', temporary, lab.PEER])],
                        stdin=sp.PIPE, stdout=sp.PIPE, stderr=sp.STDOUT)
        for raw in proc.stdout:
            line = raw.decode(errors='replace').strip()
            if line.startswith(SHOW) and 'opcode=0x0' not in line:
                say(line)
            if line == 'LOCAL_PASSKEY_REQUIRED':
                pin = screen_pin()
                if pin is not None:
                    proc.stdin.write(pin + b'\n')
                    proc.stdin.flush()
                    say('PIN_LEIDO_DE_PANTALLA (no se muestra)')
                else:
                    say('PIN_NO_ENCONTRADO_EN_PANTALLA')
                del pin
                proc.stdin.close()
            if line == 'POWER_PROBE_SUBSCRIBED':
                subscribed = True
            if line == 'POWER_SIGNAL_EMITTED':
                emitted = True
            if line.startswith('KEY_SENT'):
                sent.append(line.split()[1])
                time.sleep(1.1)
        say('AGENTE_SALIDA=' + str(proc.wait(timeout=10)))
    finally:
        if proc is not None and proc.poll() is None:
            proc.terminate()
            proc.wait(timeout=5)
        time.sleep(1.5)
        if watch is not None and watch.poll() is None:
            watch.terminate()
            watch.wait(timeout=3)
        if lab.port_open():
            clean = lab.run([*lab.TEMP, 'sh -c ' + shlex.join([lab.CLEAN, 'cleanup', temporary])],
                            timeout=9, input=(lab.KEY / 'haos-test.pub').read_bytes())
            say('TEMP_AUTH_REMOVED=' + str(b'TEMP_AUTH_REMOVED' in clean.stdout))
        for _ in range(8):
            if not lab.port_open():
                break
            time.sleep(0.4)
        say('TEMP_SSH_OPEN=' + str(lab.port_open()))
        st = lab.run([*lab.ADDON, 'bluetoothctl show; bluetoothctl devices Paired'], check=True).stdout
        say('PI_BASELINE_OK=' + str(all(x in st for x in (b'Powered: yes', b'Pairable: no', b'ActiveInstances: 0x00 (0)'))))
        say('PI_VINCULO=' + str(('Device ' + lab.PEER).encode() in st))
    for row in hid_info(since):
        say('ANDROID ' + row)
    say('ANDROID_BONDED=' + str(android_bond(since)))
    say('SUSCRITO=' + str(subscribed) + ' TECLAS_ENVIADAS=' + str(sent))
    say('EVENTOS_ANDROID=' + str(len(key_events)))
    for e in key_events:
        say('ANDROID ' + e)
    time.sleep(3)
    say('PROYECTOR=' + power())
    return 0 if sent and key_events else 3


if __name__ == '__main__':
    try:
        sys.exit(main())
    except (sp.SubprocessError, OSError, RuntimeError) as exc:
        say('INTERRUMPIDO: ' + type(exc).__name__ + ': ' + str(exc))
        sys.exit(4)

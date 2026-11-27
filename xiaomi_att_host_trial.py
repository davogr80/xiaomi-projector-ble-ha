from pathlib import Path
import os
import re
import shlex
import socket
import subprocess as sp
import sys
import threading
import time

from artifact_check import ATT_AGENT_NAME, agent_path, artifact_line, build_dir, require_artifact

DIR = Path(__file__).resolve().parent
BINARY = agent_path(DIR, ATT_AGENT_NAME)
PROMPT = build_dir(DIR) / 'XiaomiPairPrompt'
KEY = DIR.parent.parent / 'haos-ssh-test.AzWHAy'
HOST = os.environ['PI_LAN_HOST']
PEER = os.environ['XIAOMI_BLE_PEER'].upper()
PI = os.environ['PI_BLE_ADDR'].upper()
ADB = ['/opt/homebrew/bin/adb', '-s', os.environ['ANDROID_ADB_TARGET']]
BASE = ['/usr/bin/ssh', '-o', 'BatchMode=yes', '-o', 'ConnectTimeout=4', '-o', 'IdentitiesOnly=yes', '-o', 'ServerAliveInterval=5', '-o', 'ServerAliveCountMax=2']
ADDON = [*BASE, '-i', str(Path.home() / '.ssh' / os.environ['PI_SSH_KEY']), 'root@' + HOST]
TEMP = [*BASE, '-p', '22222', '-i', str(KEY / 'haos-test'), '-o', 'UserKnownHostsFile=' + str(KEY / 'known_hosts'), '-o', 'StrictHostKeyChecking=yes', 'root@' + HOST]
REMOTE = '''set -eu
p=$(mktemp /tmp/xiaomi-local-pair.XXXXXX)
trap 'rm -f "$p"' EXIT
cat > "$p"
chmod 700 "$p"
trap - EXIT
printf '%s\\n' "$p"'''
RUN = '''set -eu
p=$1
trap 'bluetoothctl pairable off >/dev/null; rm -f "$p"; bluetoothctl show | grep -E "Powered:|Pairable:|ActiveInstances"' EXIT
[ "$(tr -d '\n' </proc/1/comm)" = systemd ]
bluetoothctl pairable on >/dev/null
timeout -k 3s 124s "$p"
bluetoothctl devices Paired'''
CLEAN = '''set -eu
p=${1:-}
case "$p" in /tmp/xiaomi-local-pair.*) rm -f -- "$p";; esac
bluetoothctl pairable off >/dev/null
f=/root/.ssh/authorized_keys
if cmp -s "$f" -; then
  : > "$f"
  printf 'TEMP_AUTH_REMOVED\\n'
  systemctl stop --no-block dropbear.service
else
  printf 'TEMP_AUTH_NOT_REMOVED (key mismatch)\\n' >&2
  exit 12
fi'''

def say(text):
    print(text, flush=True)

def run(args, timeout=10, **kw):
    return sp.run(args, capture_output=True, timeout=timeout, **kw)

def port_open():
    try:
        with socket.create_connection((HOST, 22222), timeout=1):
            return True
    except OSError:
        return False

def valid(data):
    return re.fullmatch(rb'[0-9]{6}', data) is not None

def preflight(artifact=None, prompt=False):
    details = require_artifact(BINARY if artifact is None else artifact)
    say(artifact_line(details))
    if prompt and (not PROMPT.is_file() or not os.access(PROMPT, os.X_OK)):
        raise RuntimeError('Falta la ventana local ejecutable: ' + str(PROMPT))
    for f in ('haos-test', 'haos-test.pub', 'known_hosts'):
        if not (KEY / f).is_file():
            raise RuntimeError('Falta el acceso temporal preparado.')
    model = run([*ADB, 'shell', 'getprop', 'ro.product.model'], check=True).stdout.strip()
    if model != b'MiProjLAS2':
        raise RuntimeError('ADB no identifica el Xiaomi esperado.')
    state = run([*ADDON, 'bluetoothctl show'], check=True).stdout
    if not all(t in state for t in [PI.encode(), b'Powered: yes', b'Pairable: no', b'ActiveInstances: 0x00 (0)']):
        raise RuntimeError('Estado inicial de Bluetooth inesperado.')
    if port_open():
        raise RuntimeError('El puerto temporal ya está abierto; no se reutiliza.')
    say('PREFLIGHT_OK (Xiaomi, adaptador propio, SSH temporal cerrado)')

def android_bond(since):
    out = run([*ADB, 'logcat', '-d', '-v', 'threadtime', '-s', 'BondStateMachine']).stdout.decode(errors='replace')
    rows = []
    for line in out.splitlines():
        if line[:18] < since or PI not in line.upper():
            continue
        match = re.search(r'OldState:\s*(\d+)\s+NewState:\s*(\d+)', line)
        if match:
            rows.append((line[:18], *match.groups()))
    for at, old, new in rows:
        say(f'ANDROID_BOND {at} {old}->{new}')
    return rows[-1][-1] == '12' if rows else False

def main():
    preflight(prompt=True)
    if '--preflight' in sys.argv:
        assert valid(b'000000') and not valid(b'12345') and not valid(b'12345x') and not valid(b'123456\n')
        say('VALIDATOR_OK')
        return 0
    print('LISTO: pulsa Empezar en el diálogo local del Mac cuando estés mirando la proyección.',flush=True)
    ready = run([str(PROMPT), '--ready'], timeout=82)
    if ready.returncode != 0:
        say('CANCELADO ANTES DE ABRIR SSH')
        return 2
    attempted = False
    remote_file = ''
    proc = None
    observer = None
    link_events = []
    android_events = []
    try:
        attempted = True
        run([*ADDON, 'ha os import'], timeout=12, check=True)
        for _ in range(8):
            if port_open():
                break
            time.sleep(0.5)
        else:
            raise RuntimeError('SSH temporal no abrió.')
        result = run([*TEMP, REMOTE], timeout=14, check=True, input=BINARY.read_bytes())
        remote_file = result.stdout.decode('ascii').strip()
        if not re.fullmatch(r'/tmp/xiaomi-local-pair\.[a-zA-Z0-9]{6}', remote_file):
            remote_file = ''
            raise RuntimeError('Ruta temporal inesperada.')
        remote_run = 'sh -c ' + shlex.quote(RUN) + ' trial ' + remote_file
        since = run([*ADB, 'shell', 'date', '+%m-%d_%H:%M:%S'], check=True).stdout.decode().strip().replace('_', ' ') + '.000'
        observer = sp.Popen([*ADB,'logcat','-T','1','-v','threadtime','-s','BleRemoteControllerService','BluetoothHidServiceJni','BluetoothAdapterProperties','HidService','BondStateMachine'],stdout=sp.PIPE,stderr=sp.DEVNULL,text=True)
        def watch_android():
            for row in observer.stdout:
                if row[:18]<since: continue
                marker = None
                pair = re.search(r'OldState:\s*(\d{1,2})\s+NewState:\s*(\d{1,2})',row)
                if PI in row.upper() and pair: marker=f'BOND {pair[1]}->{pair[2]}'
                elif 'BleRemoteControllerService:' in row and 'pid/vid not ready by now' in row: marker='OEM_PID_VID_NOT_READY'
                elif 'BleRemoteControllerService:' in row and 'Bluetooth device is in Bonded state:' in row and PI in row.upper(): marker='OEM_SCAN_REBOND_EXISTING_PEER'
                elif 'BluetoothHidServiceJni:' in row:
                    ids=re.search(r'hid_info_callback: pid=(0x[0-9a-fA-F]{1,8}), vid=(0x[0-9a-fA-F]{1,8})',row)
                    if ids: marker=f'HID_INFO pid={ids[1]} vid={ids[2]}'
                elif 'Removing bonded device:' in row and PI in row.upper(): marker='ANDROID_REMOVED_BOND'
                if marker:
                    android_events.append(marker)
                    say('ANDROID '+row[:18]+' '+marker)
        threading.Thread(target=watch_android,daemon=True).start()
        opened = run([*ADB, 'shell', 'am', 'start', '-W', '-a', 'com.xiaomi.mitv.settings.ADD_REMOTE'], check=True).stdout
        if b'AddRemoteActivity' not in opened:
            raise RuntimeError('No se confirmó la pantalla de añadir mando.')
        say('XIAOMI_ASSISTANT_OPEN')
        proc = sp.Popen([*TEMP, remote_run], stdin=sp.PIPE, stdout=sp.PIPE, stderr=sp.STDOUT)
        pi_ok = False
        subscribed = False
        for raw in proc.stdout:
            line = raw.decode(errors='replace').strip()
            if line.startswith('Device ' + PEER):
                pi_ok = True
                say('PI_PAIRED_PEER')
            elif line.startswith(('AGENT', 'HOGP_SUBSCRIBED', 'SUSCRIPCION_RECIBIDA', 'Anuncio', 'LOCAL_PASSKEY', 'STALE_PI_BOND_REMOVED', 'Powered:', 'Pairable:', 'ActiveInstances:', 'LINK ', 'PNP_READ ', 'OBSERVE_ONLY', 'HCI_MONITOR_READY', 'HOST_REQUIRED')):
                say(line)
                if line.startswith(('LINK ', 'PNP_READ ')):
                    link_events.append(line)
                if 'SUSCRIPCION_RECIBIDA' in line or 'HOGP_SUBSCRIBED' in line:
                    subscribed = True
            if line == 'LOCAL_PASSKEY_REQUIRED':
                pin = run([str(PROMPT)], timeout=25)
                if pin.returncode == 0 and valid(pin.stdout):
                    proc.stdin.write(pin.stdout + b'\n')
                    proc.stdin.flush()
                else:
                    say('ENTRADA LOCAL CANCELADA, CADUCADA O NO VÁLIDA')
                del pin
                proc.stdin.close()
        rc = proc.wait(timeout=5)
        projected = android_bond(since)
        disconnect = any(' DISCONNECTED ' in ev for ev in link_events)
        pnp = any(ev.startswith('PNP_READ ') for ev in link_events)
        timed = []
        outstanding = {}
        request_ops = {2,4,6,8,10,12,14,16,18,22,24,29,32}
        mgmt_disconnect = 0
        for e in link_events:
            m = re.fullmatch(r'LINK (\d+) ATT direction=(TX|RX) handle=0x[0-9a-f]{4} opcode=0x([0-9a-f]{2})',e)
            if m:
                stamp, direction, op = int(m[1]), m[2], int(m[3],16)
                side = 'TX' if direction == 'RX' else 'RX'
                key = (direction, op == 29)
                reverse = (side, op == 30)
                if op in request_ops:
                    outstanding[key] = (stamp,op)
                elif reverse in outstanding:
                    _, req = outstanding[reverse]
                    if op == req+1 or (op == 1 and req != 29):
                        outstanding.pop(reverse)
            elif ' MGMT_DISCONNECT ' in e:
                mgmt_disconnect += 1
            elif ' LOCAL_DISCONNECT_COMMAND ' in e:
                at = int(e.split()[1])
                for (direction,_),(stamp,op) in outstanding.items():
                    event = f'ATT_PENDING_AT_LOCAL_CLOSE direction={direction} opcode=0x{op:02x} age_ms={at-stamp}'
                    timed.append(event)
                    say(event)
            elif ' CONNECTED ' in e or ' DISCONNECTED ' in e:
                outstanding.clear()
        say(f'ATT_SUMMARY local_close_pending={len(timed)} mgmt_disconnect={mgmt_disconnect}')
        say(f'DIAGNÓSTICO: vínculo Pi={pi_ok}, suscripción={subscribed}, vínculo Android observado al final={projected}, lectura PnP={pnp}, desconexión HCI observada={disconnect}, salida={rc}')
        return 0 if rc==0 and subscribed and (disconnect or projected) else 3
    finally:
        if observer is not None and observer.poll() is None:
            observer.terminate()
            try: observer.wait(timeout=2)
            except sp.TimeoutExpired: observer.kill()
        if proc is not None and proc.poll() is None:
            if not proc.stdin.closed:
                proc.stdin.close()
            proc.terminate()
            proc.wait(timeout=5)
        if attempted:
            if port_open():
                clean_arg = 'sh -c ' + shlex.quote(CLEAN) + ' cleanup ' + shlex.quote(remote_file)
                cleanup = run([*TEMP, clean_arg], timeout=9, input=(KEY / 'haos-test.pub').read_bytes())
                say('AUTORIZACIÓN TEMPORAL RETIRADA' if b'TEMP_AUTH_REMOVED' in cleanup.stdout else 'AVISO: no se confirmó la retirada de la autorización temporal')
            say('SSH TEMPORAL ABIERTO' if port_open() else 'SSH TEMPORAL CERRADO')
            state = run([*ADDON, 'bluetoothctl show; bluetoothctl devices Paired']).stdout
            for line in state.splitlines():
                if line.strip().startswith((b'Powered:', b'Pairable:', b'ActiveInstances:')):
                    say('ESTADO FINAL ' + line.decode().strip())
            say('ESTADO FINAL VÍNCULO PI=' + str(('Device ' + PEER).encode() in state))

if __name__ == '__main__':
    try:
        sys.exit(main())
    except (sp.SubprocessError, OSError, ValueError, RuntimeError) as exc:
        say('ENSAYO INTERRUMPIDO: ' + type(exc).__name__ + (': ' + str(exc) if type(exc) is RuntimeError else ''))
        sys.exit(4)

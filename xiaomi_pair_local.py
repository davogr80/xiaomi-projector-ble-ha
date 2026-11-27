from pathlib import Path
import os
import re
import shlex
import socket
import subprocess as sp
import sys
import time

from artifact_check import agent_path, artifact_line, require_artifact

DIR = Path(__file__).resolve().parent
BINARY = agent_path(DIR)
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
bluetoothctl pairable on >/dev/null
if bluetoothctl devices Paired | grep -Fqi "Device $(printf '%s' "$XIAOMI_BLE_PEER") "; then
  bluetoothctl remove "$XIAOMI_BLE_PEER" >/dev/null
  if bluetoothctl devices Paired | grep -Fqi "Device $(printf '%s' "$XIAOMI_BLE_PEER") "; then exit 13; fi
  printf 'STALE_PI_BOND_REMOVED\\n'
fi
timeout -k 2s 120s "$p"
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


def preflight(artifact=None):
    details = require_artifact(BINARY if artifact is None else artifact)
    say(artifact_line(details))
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


def screen_pin(deadline=20):
    """Lee el PIN de 6 dígitos que muestra el Xiaomi. Solo en memoria; nunca se imprime."""
    end = time.time() + deadline
    while time.time() < end:
        r = run([*ADB, 'shell', 'uiautomator dump /sdcard/.u.xml >/dev/null 2>&1; cat /sdcard/.u.xml; rm -f /sdcard/.u.xml'], timeout=10)
        for t in re.findall(rb'text="([^"]{1,40})"', r.stdout):
            c = re.sub(rb'\s', b'', t)
            if valid(c):
                return c
        time.sleep(0.7)
    return None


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
    preflight()
    if '--preflight' in sys.argv:
        assert valid(b'000000') and not valid(b'12345') and not valid(b'12345x') and not valid(b'123456\n')
        say('VALIDATOR_OK')
        return 0
    attempted = False
    ui = False
    remote_file = ''
    proc = None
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
        ui = True
        opened = run([*ADB, 'shell', 'am', 'start', '-W', '-a', 'com.xiaomi.mitv.settings.ADD_REMOTE'], check=True).stdout
        if b'AddRemoteActivity' not in opened:
            raise RuntimeError('No se confirmó la pantalla de añadir mando.')
        say('XIAOMI_ASSISTANT_OPEN')
        proc = sp.Popen([*TEMP, remote_run], stdin=sp.PIPE, stdout=sp.PIPE, stderr=sp.STDOUT)
        pi_ok = False
        for raw in proc.stdout:
            line = raw.decode(errors='replace').strip()
            if line.startswith('Device ' + PEER):
                pi_ok = True
                say('PI_PAIRED_PEER')
            elif line.startswith(('AGENT', 'HCI_MONITOR', 'Anuncio', 'LOCAL_PASSKEY', 'STALE_PI_BOND_REMOVED', 'Powered:', 'Pairable:', 'ActiveInstances:', 'SMP failure', 'panic:')):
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
        rc = proc.wait(timeout=5)
        projected = android_bond(since)
        say(f'VERIFICACIÓN: vínculo Pi={pi_ok}, vínculo Android={projected}, salida={rc}')
        if rc == 0 and pi_ok and projected:
            peer = PEER
            for phase in ('ANTES', 'DESPUÉS'):
                if phase == 'DESPUÉS':
                    result = run([*ADDON, 'bluetoothctl --timeout 8 disconnect ' + peer], timeout=12)
                    say('DESCONECTAR: ' + str(b'Disconnection successful' in result.stdout))
                    time.sleep(2)
                state = run([*ADDON, 'bluetoothctl info ' + peer], check=True).stdout
                for row in state.splitlines():
                    if row.strip().startswith((b'Bonded:', b'Connected:', b'LE.Bonded:', b'LE.Connected:')):
                        say(phase + ' PI ' + row.decode().strip())
                say(phase + ' ANDROID último estado de vínculo BONDED=' + str(android_bond(since)))
        return 0 if rc == 0 and pi_ok and projected else 3
    finally:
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
        if ui:
            run([*ADB, 'shell', 'input', 'keyevent', '3'])


if __name__ == '__main__':
    try:
        sys.exit(main())
    except (sp.SubprocessError, OSError, ValueError, RuntimeError) as exc:
        say('ENSAYO INTERRUMPIDO: ' + type(exc).__name__ + (': ' + str(exc) if type(exc) is RuntimeError else ''))
        sys.exit(4)

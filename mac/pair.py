#!/usr/bin/env python3
"""Send user-entered passkey over SSH stdin, never via argv, file or logs."""
import argparse
from pathlib import Path
import os
import re
import shlex
import subprocess

BUILD = Path(__file__).resolve().parents[1] / '.build'
REMOTE = '''set -eu
p=$1
shift
trap 'rm -f -- "$p"' EXIT
state=$(bluetoothctl show)
printf '%s\\n' "$state" | grep -q 'Powered: yes'
printf '%s\\n' "$state" | grep -q 'Pairable: no'
printf '%s\\n' "$state" | grep -q 'ActiveInstances: 0x00 (0)'
if bluetoothctl devices Paired | grep -Fqi "Device $1 "; then
    printf 'ALREADY_PAIRED\\n'
    exit 0
fi
trap 'bluetoothctl pairable off >/dev/null; rm -f -- "$p"' EXIT
bluetoothctl pairable on >/dev/null
XIAOMI_BLE_PEER=$1 timeout -k 2s 90s "$p"
bluetoothctl devices Paired | grep -Fqi "Device $1 "
printf 'PI_PAIRED_PEER\\n'
'''
UPLOAD = '''set -eu
p=$(mktemp /tmp/xiaomi-pair.XXXXXX)
trap 'rm -f -- "$p"' EXIT
cat >"$p"
chmod 700 "$p"
trap - EXIT
printf '%s\\n' "$p"
'''


def valid_mac(s):
    return re.fullmatch(r'(?:[0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}', s) is not None


def valid_passkey(data):
    return re.fullmatch(rb'[0-9]{6}', data) is not None


def cmd_script(s, *args):
    return 'sh -c ' + shlex.join([s, 'xiaomi-pair', *args])


def main():
    parser = argparse.ArgumentParser(description='Emparejamiento autorizado de una Pi con un Xiaomi por BLE')
    parser.add_argument('--check-config', action='store_true', help='valida parámetros y compilación; no conecta a la Pi')
    args = parser.parse_args()
    peer = os.environ.get('XIAOMI_BLE_PEER', '').upper()
    target = os.environ.get('PI_SSH_TARGET', '')
    if not valid_mac(peer) or not re.fullmatch(r'[a-zA-Z0-9][a-zA-Z0-9_.@-]*', target):
        parser.error('define XIAOMI_BLE_PEER y PI_SSH_TARGET')
    agent, prompt = BUILD / 'hogp-local-pair', BUILD / 'XiaomiPairPrompt'
    if not agent.is_file() or not os.access(prompt, os.X_OK):
        parser.error('compila primero el agente Linux y el diálogo Mac')
    if args.check_config:
        print('PAIR_CONFIG_OK')
        return 0
    if subprocess.run([prompt, '--ready'], stdout=subprocess.DEVNULL, timeout=82).returncode:
        print('Cancelado antes de conectar a la Pi')
        return 2
    ssh = ['ssh', '-T', '-o', 'BatchMode=yes', '-o', 'StrictHostKeyChecking=yes', '-o', 'ConnectTimeout=5', '-o', 'ServerAliveInterval=5', '-o', 'ServerAliveCountMax=2', target]
    stage = subprocess.run([*ssh, UPLOAD], input=agent.read_bytes(), stdout=subprocess.PIPE, check=True, timeout=20)
    path = stage.stdout.decode().strip()
    if not re.fullmatch(r'/tmp/xiaomi-pair\.[A-Za-z0-9]{6}', path):
        raise RuntimeError('Ruta temporal inesperada')
    p = None
    try:
        p = subprocess.Popen([*ssh, cmd_script(REMOTE, path, peer)], stdin=subprocess.PIPE, stdout=subprocess.PIPE)
        for raw in p.stdout:
            line = raw.decode(errors='replace').strip()
            if line == 'LOCAL_PASSKEY_REQUIRED':
                try:
                    pin = subprocess.run([prompt], stdout=subprocess.PIPE, timeout=25)
                    if pin.returncode == 0 and valid_passkey(pin.stdout):
                        p.stdin.write(pin.stdout + b'\n')
                        p.stdin.flush()
                    else:
                        print('Entrada local cancelada, caducada o no válida', flush=True)
                    del pin
                finally:
                    p.stdin.close()
            elif line in {'PI_PAIRED_PEER', 'ALREADY_PAIRED', 'LOCAL_PASSKEY_SUBMITTED', 'LOCAL_PASSKEY_NOT_SUBMITTED', 'Anuncio y scan response aceptados', 'AGENT_READY KeyboardDisplay'}:
                print(line, flush=True)
        return p.wait(timeout=6)
    finally:
        if p is not None and p.poll() is None:
            p.terminate()
            p.wait(timeout=6)
        subprocess.run([*ssh, 'rm -f -- ' + shlex.quote(path)], check=True, timeout=10)


if __name__ == '__main__':
    try:
        raise SystemExit(main())
    except (subprocess.SubprocessError, OSError, RuntimeError) as exc:
        print(f'Prueba interrumpida: {type(exc).__name__}', flush=True)
        raise SystemExit(4)

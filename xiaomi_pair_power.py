#!/usr/bin/env python3
"""Alta de la Pi como segundo mando + apagado BLE, con verificación y reintento.

- Borra solo la entrada obsoleta del Xiaomi en la Pi (nunca el mando original).
- Abre «Añadir mando» en el Xiaomi y lee el PIN de su pantalla por ADB:
  el PIN vive solo en memoria, no se imprime ni se guarda.
- El agente de la Pi mantiene HID+DIS vivos mientras Android abre el mando y
  lee el PnP ID; tras la suscripción HOGP envía Power (pulsar y soltar).
- El envío de la señal no basta: se confirma el apagado real por pérdida de
  ADB. Solo se reintenta el ciclo completo si Power NUNCA llegó a enviarse
  (sin suscripción o enlace caído antes de pulsar) — nunca si ya se pulsó y
  solo falta confirmarlo, porque Power es una tecla de alternancia y repetir
  a ciegas podría volver a encenderlo.
"""
import re
import shlex
import subprocess as sp
import sys
import time
from pathlib import Path

import xiaomi_att_host_trial as lab
from xiaomi_pair_local import screen_pin, android_bond

DIR = Path(__file__).resolve().parent
BINARY = DIR / 'pi-pair-power'
MAX_ATTEMPTS = 3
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
timeout -k 3s 165s "$p" --mode pair-power || rc=$?
bluetoothctl pairable off >/dev/null
exit "$rc"
'''
SHOW = ('AGENT', 'HOST_MGMT', 'HCI_MONITOR', 'Anuncio', 'LOCAL_PASSKEY', 'STALE_PI',
        'PNP_READ', 'HOGP_SUBSCRIBED', 'POWER_', 'panic', 'LINK ', 'ALREADY')


def say(s):
    print(time.strftime('%H:%M:%S'), s, flush=True)


def power():
    out = lab.run([*lab.ADB, 'shell', 'dumpsys', 'power'], timeout=5).stdout
    m = re.search(rb'mWakefulness=(\w+)', out)
    return m[1].decode() if m else 'unknown'


def hid_info(since):
    try:
        out = lab.run([*lab.ADB, 'logcat', '-d', '-v', 'threadtime', '-t', since], timeout=45).stdout.decode(errors='replace')
    except sp.TimeoutExpired:
        say('HID_INFO_LOGCAT_TIMEOUT (diagnóstico omitido, no afecta al apagado)')
        return []
    keep = []
    for line in out.splitlines():
        if re.search(r'hid_info_callback|dis_gatt_c_read_dis_value_cmpl|xiaomi_rc_record_valid|virtual_unplug|btif_hh_remove_device', line):
            keep.append(line[:18] + ' ' + line[line.find(': ') + 2:].strip())
    return keep


def real_power_off(timeout=25):
    """Confirma el apagado solo por fallo de transporte ADB sostenido.

    Un timeout del propio comando es ambiguo, no evidencia de apagado.
    """
    deadline = time.time() + timeout
    failures = 0
    while time.time() < deadline:
        try:
            r = lab.run([*lab.ADB, 'shell', 'true'], timeout=4)
        except sp.TimeoutExpired:
            say('ADB_PROBE_TIMEOUT (no cuenta como apagado)')
            failures = 0
            time.sleep(1)
            continue
        if r.returncode != 0:
            failures += 1
            if failures >= 2:
                return True
        else:
            failures = 0
        time.sleep(1)
    return False


def attempt_once():
    """Devuelve ('confirmado' | 'reintentable' | 'ambiguo', detalle)."""
    since = lab.run([*lab.ADB, 'shell', 'date', '+%m-%d_%H:%M:%S'], check=True).stdout.decode().strip().replace('_', ' ') + '.000'
    temporary = ''
    proc = None
    emitted = subscribed = dropped = False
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
            if line == 'POWER_LINK_DROPPED_BEFORE_SEND':
                dropped = True
        say('AGENTE_SALIDA=' + str(proc.wait(timeout=10)))
    finally:
        if proc is not None and proc.poll() is None:
            proc.terminate()
            proc.wait(timeout=5)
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
    say('SUSCRITO=' + str(subscribed) + ' POWER_ENVIADO=' + str(emitted) + ' ENLACE_CAIDO=' + str(dropped))
    if not emitted:
        # Nunca se llegó a pulsar nada (sin suscripción o el enlace cayó
        # antes de enviar): repetir el ciclo completo es seguro, Power
        # nunca salió de la Pi.
        return 'reintentable', 'no se envió ninguna pulsación'
    confirmed = real_power_off()
    say('APAGADO_REAL_CONFIRMADO=' + str(confirmed))
    if confirmed:
        return 'confirmado', 'apagado real verificado por pérdida de ADB'
    # Se pulsó Power, pero no se pudo confirmar el apagado. Repetir el ciclo
    # aquí sería peligroso: Power es una tecla de alternancia (toggle). Si
    # el proyector SÍ se apagó y simplemente no lo detectamos a tiempo,
    # una segunda pulsación automática lo encendería de nuevo sin que nadie
    # lo pidiera. Mejor parar y que la persona decida con la pantalla real
    # delante, en vez de arriesgar un encendido no solicitado.
    return 'ambiguo', 'Power se envió pero no se pudo confirmar el apagado'


def main():
    lab.preflight()
    if power() != 'Awake':
        raise RuntimeError('El proyector no está despierto.')
    for attempt in range(1, MAX_ATTEMPTS + 1):
        say(f'=== INTENTO {attempt}/{MAX_ATTEMPTS} ===')
        result, detail = attempt_once()
        if result == 'confirmado':
            say('APAGADO_CONFIRMADO_OK')
            return 0
        if result == 'ambiguo':
            say('DETENIDO_SIN_REINTENTAR: ' + detail + ' — Power es un interruptor; '
                'reintentar a ciegas podría volver a encenderlo. Comprueba el '
                'proyector a simple vista antes de repetir nada.')
            return 5
        if attempt < MAX_ATTEMPTS:
            say(f'REINTENTANDO ({detail}): no se envió ninguna pulsación, es seguro repetir el ciclo.')
            time.sleep(3)
    say('AGOTADOS_LOS_INTENTOS_SIN_LLEGAR_A_ENVIAR_POWER')
    return 3


if __name__ == '__main__':
    try:
        sys.exit(main())
    except (sp.SubprocessError, OSError, RuntimeError) as exc:
        say('INTERRUMPIDO: ' + type(exc).__name__ + ': ' + str(exc))
        sys.exit(4)

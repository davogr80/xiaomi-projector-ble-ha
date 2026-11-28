from pathlib import Path
import os
import re
import selectors
import shlex
import socket
import subprocess as sp
import sys
import time

from artifact_check import agent_path, artifact_line, require_artifact
from xiaomi_bond_state import bond_verdict, parse_dumpsys_bond
from xiaomi_pin import PIN_COMMAND

DIR = Path(__file__).resolve().parent
BINARY = agent_path(DIR)
KEY = Path(os.environ.get('HAOS_TEST_DIR', str(DIR.parent.parent / 'haos-ssh-test.AzWHAy')))
HOST = os.environ['PI_LAN_HOST']
PEER = os.environ['XIAOMI_BLE_PEER'].upper()
PI = os.environ['PI_BLE_ADDR'].upper()
PEER_RE = re.compile(r'[0-9A-Fa-f]{2}(?::[0-9A-Fa-f]{2}){5}')


def valid_peer(value):
    """Only a canonical six-octet MAC may ever be passed to `bluetoothctl remove`."""
    return isinstance(value, str) and PEER_RE.fullmatch(value) is not None
ADB = ['/opt/homebrew/bin/adb', '-s', os.environ['ANDROID_ADB_TARGET']]
ADVERT_READY = 'Anuncio y scan response aceptados'
ASSISTANT = 'com.xiaomi.mitv.settings.ADD_REMOTE'
FOREGROUND = 'dumpsys activity activities | grep mResumedActivity'
RESUMED_COMPONENT = re.compile(rb'\bmResumedActivity:\s+ActivityRecord\{[^}\n]*?\su\d+\s+([^/\s]+)/([^\s}]+)')
PAIR_WINDOW = re.compile(r'PAIR_WINDOW elapsed_s=\d+ le_connections=(unknown|\d+)(?: NO_LE_ACTIVITY)?')
PAIR_WINDOW_FINAL = re.compile(r'PAIR_WINDOW_FINAL elapsed_s=\d+ le_connections=(unknown|\d+)(?: NO_LE_ACTIVITY)?')
LE_LINK = re.compile(r'LINK \d+ (?:CONNECTED|CONNECTED_OTHER|LE_CONNECTION_FAILED) ')
AGENT_LINE = re.compile(
    r'AGENT(?:_READY (?:KeyboardOnly|KeyboardDisplay)| Cancel|_(?:OBSERVE|REQUEST_PASSKEY) peer_match=(?:true|false)'
    r'| Xiaomi method=(?:RequestPinCode|DisplayPinCode|DisplayPasskey|RequestConfirmation'
    r'|RequestAuthorization|AuthorizeService) \(sin autorizar\))')
SHOW = ('HCI_MONITOR', 'LINK ', 'HOST_MGMT_OK', 'REMOTE_EXIT=', 'Anuncio',
        'ADV_CONFIG', 'PAIR_WINDOW', 'PAIR_COMMISSION_BOND', 'LOCAL_PASSKEY',
        'STALE_PI_BOND_REMOVED', 'PEER_INVALID',
        'Powered:', 'Pairable:', 'ActiveInstances:', 'SMP failure')
BLOCKING_BOND_STATES = ('STALE', 'IN_PROGRESS')
PIN_READ_SECONDS = 45
BASE = ['/usr/bin/ssh', '-o', 'BatchMode=yes', '-o', 'ConnectTimeout=4', '-o', 'IdentitiesOnly=yes', '-o', 'ServerAliveInterval=5', '-o', 'ServerAliveCountMax=2']
ADDON = [*BASE, '-i', str(Path.home() / '.ssh' / os.environ['PI_SSH_KEY']), 'root@' + HOST]
TEMP = [*BASE, '-p', '22222', '-i', str(KEY / 'haos-test'), '-o', 'UserKnownHostsFile=' + str(KEY / 'known_hosts'), '-o', 'StrictHostKeyChecking=yes', 'root@' + HOST]
REMOTE = '''set -eu
p=$(mktemp /mnt/data/xiaomi-local-pair.XXXXXX)
trap 'rm -f "$p"' EXIT
cat > "$p"
chmod 700 "$p"
trap - EXIT
printf '%s\\n' "$p"'''
RUN = '''set -eu
p=$1
trap 'bluetoothctl pairable off >/dev/null; rm -f "$p"; bluetoothctl show | grep -E "Powered:|Pairable:|ActiveInstances"' EXIT
if ! printf '%s' "$XIAOMI_BLE_PEER" | grep -Eqi '^[[:xdigit:]]{2}(:[[:xdigit:]]{2}){5}$'; then
  printf 'PEER_INVALID\n'
  exit 17
fi
"$p" --check-host
paired=$(bluetoothctl devices Paired)
if printf '%s\n' "$paired" | grep -Eqi "^Device $XIAOMI_BLE_PEER([[:space:]]|$)"; then
  bluetoothctl remove "$XIAOMI_BLE_PEER" >/dev/null
  paired=$(bluetoothctl devices Paired)
  if printf '%s\n' "$paired" | grep -Eqi "^Device $XIAOMI_BLE_PEER([[:space:]]|$)"; then exit 13; fi
  printf 'STALE_PI_BOND_REMOVED\\n'
fi
bluetoothctl pairable on >/dev/null
state=$(bluetoothctl show)
if ! echo "$state" | grep -Fq 'Pairable: yes'; then
  echo 'PAIRABLE_ENABLE_FAILED'
  exit 14
fi
echo 'Pairable: yes'
set --
if [ "${XIAOMI_ADV_NO_COD:-0}" = 1 ]; then set -- --adv-no-cod; fi
rc=0
timeout -k 2s 165s "$p" --mode pair "$@" || rc=$?
printf 'REMOTE_EXIT=%s\\n' "$rc"
bluetoothctl devices Paired
exit "$rc"'''
CLEAN = r'''set -u
rc=0
p=${1:-}
case "$p" in /tmp/xiaomi-local-pair.*|/mnt/data/xiaomi-local-pair.*) rm -f -- "$p" || rc=1;; esac
bluetoothctl pairable off >/dev/null || rc=1
f=/root/.ssh/authorized_keys
IFS=' ' read -r type key comment
if [ -z "$type" ] || [ -z "$key" ]; then exit 12; fi
tmp=$(mktemp "$f.XXXXXX") || exit 12
trap 'rm -f -- "$tmp"' EXIT
if awk -v type="$type" -v key="$key" '
    $1 == type && $2 == key { found=1; next }
    { print }
    END { if (!found) exit 1 }
' "$f" > "$tmp" && mv -f -- "$tmp" "$f"; then
  printf 'TEMP_AUTH_REMOVED\n'
  systemctl stop --no-block dropbear.service || rc=1
else
  printf 'TEMP_AUTH_NOT_REMOVED\n' >&2
  exit 12
fi
exit "$rc"'''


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


def remaining(deadline):
    seconds = deadline - time.monotonic()
    if seconds <= 0:
        raise TimeoutError('Plazo del ensayo agotado.')
    return seconds


def pipe_lines(pipe, deadline):
    pending = b''
    with selectors.DefaultSelector() as selector:
        selector.register(pipe, selectors.EVENT_READ)
        while True:
            if not selector.select(remaining(deadline)):
                raise TimeoutError('Plazo del ensayo agotado.')
            data = os.read(pipe.fileno(), 65536)
            if not data:
                if pending:
                    yield pending
                return
            lines = (pending + data).split(b'\n')
            pending = lines.pop()
            for line in lines:
                remaining(deadline)
                yield line


def screen_pin(deadline=None):
    """Lee el PIN del diálogo con un plazo que incluye cada llamada ADB.

    El agente Go espera hasta 60 s (el mismo tope que el daemon); 45 s de
    sondeo dejan margen para que el diálogo aparezca después del
    RequestPasskey sin agotar la ventana.
    """
    end = min(deadline, time.monotonic() + PIN_READ_SECONDS) if deadline is not None else time.monotonic() + PIN_READ_SECONDS
    while (left := end - time.monotonic()) > 0:
        try:
            result = run([*ADB, 'shell', PIN_COMMAND], timeout=min(16, left))
        except (sp.SubprocessError, OSError, RuntimeError, TimeoutError):
            # Un intento lento o fallido no aborta el ensayo: se reintenta
            # mientras quede plazo (el agente Go espera hasta 29 s).
            time.sleep(max(0, min(0.7, end - time.monotonic())))
            continue
        pin = result.stdout.rstrip(b'\r\n')
        if result.returncode == 0 and valid(pin):
            return pin
        time.sleep(max(0, min(0.7, end - time.monotonic())))
    return None


def deliver_passkey(proc, deadline):
    """Lee el PIN del diálogo y lo entrega al agente por su entrada estándar.

    Es la ruta que el agente pide con RequestPasskey: el código sale de ADB y
    se escribe tal cual (seis dígitos + salto de línea), nunca se imprime. No
    se cierra stdin: la ventana del agente admite más de un RequestPasskey y
    cerrarlo haría fallar el reintento de Android con el tubo roto.
    """
    pin = screen_pin(deadline)
    if pin is None:
        say('PIN_NO_ENCONTRADO_EN_PANTALLA')
        return False
    try:
        proc.stdin.write(pin + b'\n')
        proc.stdin.flush()
    except (BrokenPipeError, OSError):
        # El agente remoto ya no escucha (ventana cerrada o proceso muerto).
        say('PIN_NO_ENTREGADO_AGENTE_CERRADO')
        return False
    finally:
        del pin
    say('PIN_LEIDO_DE_PANTALLA (no se muestra)')
    return True


# El filtrado se hace EN el proyector: sspRequestCallback de BondStateMachine
# escribe el passkey en logcat, así que solo vuelven las líneas de
# createBond (sin PIN) por el transporte de HA. logcat solo sirve para contar
# intentos; nunca para afirmar cuál es el vínculo actual.
CREATEBOND_LOG = (
    "logcat -d -v threadtime -s BondStateMachine | grep 'bondStateChangeCallback'"
    " | grep -Eiv 'ssp|passkey|pin'"
)
CREATEBOND_CALLBACK = re.compile(
    r'\bbondStateChangeCallback:\s+Status:\s+(\d+)\s+Address:\s+(\S+)\s+newState:'
)
ANDROID_TS = re.compile(r'(\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d{3})')
# BT_STATUS_* (0 SUCCESS, 1 FAIL, 2 NOT_READY, 3 NOMEM, 4 BUSY) is the terminal
# result of one bond operation. Values 10/11/12 in this firmware's callback
# line are bond-state echoes (`Status: 12 ... newState: 0`, see
# docs/daemon.md §7.4) and are counted separately: treating them as failures
# inflated `fail` and made two captures of the same run disagree.
CREATEBOND_TERMINAL_STATUSES = frozenset(range(5))
STATUS4_COOLDOWN = 'Status 4 = cooldown 2 s Xiaomi (unbond&bond time <= 2s) tras Status 1'
# Motivos nativos de un Status: 1 (BT_STATUS_FAIL). El filtrado se hace EN el
# proyector (bt-btm/bt-l2cap/bt-btif/BTIF_STORAGE y nada con ssp/passkey/pin/key)
# y aquí solo se cuentan categorías conocidas: nunca se imprime una línea cruda,
# una MAC ni un número de seis dígitos.
NATIVE_BOND_DIAG_LOG = (
    "logcat -d -v threadtime | grep -E 'bt-btm|bt-l2cap|bt-btif|BTIF_STORAGE'"
    " | grep -Eiv 'ssp|passkey|pin|key'"
)
NATIVE_FORBIDDEN = re.compile(r'ssp|passkey|pin|key', re.I)
NATIVE_BOND_REASONS = (
    ('already_busy', re.compile(r'already busy', re.I)),
    ('topology_limitation', re.compile(r'topology limitation', re.I)),
    ('no_resources', re.compile(r'no resources', re.I)),
    ('hh_connect', re.compile(r'hh[_ ]?(?:connect|open)', re.I)),
    ('xiaomi_rc_found', re.compile(r'xiaomi[_ ]?rc|is_xiaomi_rc', re.I)),
    ('unbond_cooldown', re.compile(r'unbond\s*&\s*bond|unbond_time', re.I)),
)
EARLY_MIN_FAIL = 2
EARLY_MIN_BUSY = 3
EARLY_DRAIN_SECONDS = 20


def android_clock():
    """Hora actual del reloj Android, con el mismo formato que logcat.

    Devuelve None si el reloj no se puede leer: un dato ausente nunca se
    sustituye por una hora inventada ni por el reloj del Mac.
    """
    try:
        raw = run([*ADB, 'shell', 'date', '+%m-%d_%H:%M:%S'],
                  timeout=10, check=True).stdout.decode().strip().replace('_', ' ')
    except (sp.SubprocessError, OSError):
        return None
    if re.fullmatch(r'\d{2}-\d{2} \d{2}:\d{2}:\d{2}', raw) is None:
        return None
    return raw + '.000'


def _android_timestamp(line):
    match = ANDROID_TS.search(line)
    if match is None:
        return None
    try:
        parsed = time.strptime(match[1], '%m-%d %H:%M:%S.%f')
    except ValueError:
        return None
    return parsed[:6] + (int(match[1][-3:]),)


def _in_window(ts, start, end):
    """[inicio, fin] inclusivo; maneja el cruce de medianoche."""
    if ts is None or start is None:
        return False
    if end is None:
        return ts >= start
    if start <= end:
        return start <= ts <= end
    return ts >= start or ts <= end


def android_createbond_status(start, end):
    """Cuenta callbacks terminales del peer exacto dentro de la ventana.

    La ventana usa el reloj Android de inicio y fin, no el del Mac. Las líneas
    idénticas se deduplican: el recuento es de líneas distintas, no de
    intentos, y así se informa. logcat sigue siendo solo un contador de
    eventos pasados; nunca decide el vínculo actual.
    """
    if start is None:
        # Sin reloj Android no hay ventana: ni cero ni recuento inventados.
        say('ANDROID_CREATEBOND_STATUS unavailable=NO_ANDROID_CLOCK')
        return {'busy': None, 'fail': None, 'terminal': None,
                'duplicates': None, 'state_echo': None, 'available': False}
    out = run([*ADB, 'shell', CREATEBOND_LOG], timeout=15).stdout.decode(errors='replace')
    window_start = _android_timestamp(start)
    window_end = _android_timestamp(end) if end else None
    busy = fail = terminal = duplicates = state_echo = 0
    seen = set()
    for raw in out.splitlines():
        line = raw.rstrip('\r')
        match = CREATEBOND_CALLBACK.search(line)
        if not match or match[2].upper() != PI:
            continue
        if not _in_window(_android_timestamp(line), window_start, window_end):
            continue
        status = int(match[1])
        if status not in CREATEBOND_TERMINAL_STATUSES:
            state_echo += 1
            continue
        if line in seen:
            duplicates += 1
            continue
        seen.add(line)
        terminal += 1
        busy += status == 4
        fail += status not in (0, 4)
    window = 'UNAVAILABLE' if start is None else start + '..' + (end or 'UNKNOWN')
    # Un Status: 4 solo es el cooldown de 2 s de Xiaomi cuando antes hubo un
    # Status: 1 en la misma ventana; aislado sigue siendo el callback BUSY del
    # stack. El campo `cooldown` hace explícita esa lectura.
    cooldown = busy > 0 and fail > 0
    # Metadatos saneados: solo recuentos y ventana; nunca la línea cruda, la
    # dirección del peer ni material de emparejamiento.
    say(f'ANDROID_CREATEBOND_STATUS busy={busy} fail={fail} terminal={terminal} '
        f'duplicates={duplicates} state_echo={state_echo} '
        f'cooldown={"2s_after_status1" if cooldown else "none"} window={window}')
    return {'busy': busy, 'fail': fail, 'terminal': terminal,
            'duplicates': duplicates, 'state_echo': state_echo,
            'cooldown': cooldown, 'available': start is not None}


def android_native_bond_diag(start, end):
    """Cuenta motivos nativos conocidos del Status: 1 dentro de la ventana.

    Solo se imprimen contadores por categoría: las líneas crudas, las MAC y
    cualquier material de emparejamiento (ssp/passkey/pin/key) se descartan dos
    veces, en el proyector y otra vez aquí.
    """
    counts = {name: 0 for name, _ in NATIVE_BOND_REASONS}
    if start is None:
        say('NATIVE_BOND_DIAG unavailable=NO_ANDROID_CLOCK')
        return {**counts, 'available': False}
    out = run([*ADB, 'shell', NATIVE_BOND_DIAG_LOG], timeout=15).stdout.decode(errors='replace')
    window_start = _android_timestamp(start)
    window_end = _android_timestamp(end) if end else None
    for raw in out.splitlines():
        line = raw.rstrip('\r')
        if NATIVE_FORBIDDEN.search(line):
            continue
        if not _in_window(_android_timestamp(line), window_start, window_end):
            continue
        for name, pattern in NATIVE_BOND_REASONS:
            if pattern.search(line):
                counts[name] += 1
    window = start + '..' + (end or 'UNKNOWN')
    say('NATIVE_BOND_DIAG ' + ' '.join(f'{name}={value}' for name, value in counts.items())
        + ' window=' + window)
    return {**counts, 'available': True}


def early_bond_rejection(status):
    """¿Android ya rechazó createBond con 0 conexiones LE? No se espera nada más."""
    if not status.get('available'):
        return False
    fail = status.get('fail') or 0
    busy = status.get('busy') or 0
    return fail >= EARLY_MIN_FAIL or busy >= EARLY_MIN_BUSY


def drain_remote(proc, deadline):
    """Drena la salida remota hasta que cierre limpio tras SIGTERM.

    El trap del proceso remoto retira el anuncio MGMT y deja `Pairable: off`;
    matarlo sin drenar dejaría `ActiveInstances` sucio para el siguiente ensayo.
    """
    end = min(deadline, time.monotonic() + EARLY_DRAIN_SECONDS)
    try:
        for raw in pipe_lines(proc.stdout, end):
            line = raw.decode(errors='replace').rstrip('\r')
            if line.startswith(SHOW) or AGENT_LINE.fullmatch(line):
                say(line)
    except (TimeoutError, OSError, ValueError):
        pass
    try:
        proc.wait(timeout=max(1.0, min(EARLY_DRAIN_SECONDS, end - time.monotonic())))
    except (sp.TimeoutExpired, OSError, ValueError):
        pass


def read_current_android_bond():
    """Lee el vínculo actual del peer desde un volcado de solo lectura.

    Este firmware (MiProjLAS2, Android 6.0.1) no siempre lista vínculos en
    dumpsys. Si el volcado no es concluyente se devuelve UNKNOWN: las
    transiciones de logcat son eventos pasados y el buffer puede haber
    perdido la retirada, así que una transición antigua no demuestra el
    vínculo de ahora.
    """
    result = run([*ADB, 'shell', 'dumpsys bluetooth_manager'], timeout=15, check=True)
    return parse_dumpsys_bond(result.stdout, PI)


def open_assistant(deadline):
    """Abre «Añadir mando» solo cuando el anuncio ya está aceptado.

    Si el asistente barre antes de que la Pi anuncie, guarda una entrada sin
    registro de escaneo y createBond se resuelve en milisegundos sin llegar a
    emitir ninguna conexión LE.
    """
    opened = run([*ADB, 'shell', 'am', 'start', '-W', '-a', ASSISTANT], timeout=min(10, remaining(deadline)), check=True).stdout
    if b'AddRemoteActivity' not in opened:
        raise RuntimeError('No se confirmó la pantalla de añadir mando.')
    say('XIAOMI_ASSISTANT_OPEN')


def projector_available(timeout=10, *, launcher_only=False):
    result = run([*ADB, 'shell', FOREGROUND], timeout=timeout)
    activities = RESUMED_COMPONENT.findall(result.stdout)
    if result.returncode == 0 and activities and all(
        package == b'com.google.android.leanbacklauncher' or (
            not launcher_only and package == b'com.xiaomi.mitv.settings'
            and activity.rsplit(b'.', 1)[-1] == b'AddRemoteActivity')
        for package, activity in activities
    ):
        return True
    say('PROJECTOR_BUSY_USER_WATCHING')
    return False


def gate_bond_state(token, opt_in=False):
    """Barrera de solo lectura del vínculo; devuelve un estado de salida o None.

    No hay ciclo automático de Bluetooth: en este firmware los métodos Binder
    para desactivar o activar el adaptador exigen BLUETOOTH_ADMIN y el UID del
    shell no lo tiene (BluetoothManagerService lo deniega), así que el
    adaptador solo se reinicia a mano desde los ajustes del proyector.
    """
    if opt_in:
        say('BT_RESTART_AUTOMATIC_UNAVAILABLE: XIAOMI_BT_RESTART se ignora; '
            'el shell no tiene BLUETOOTH_ADMIN para el servicio bluetooth_manager.')
    if token in BLOCKING_BOND_STATES:
        say('ANDROID_STALE_BOND_NEEDS_UNPAIR token=' + token)
        if token == 'IN_PROGRESS':
            say('BT_RESTART_MANUAL_REQUIRED: desactiva y vuelve a activar Bluetooth '
                'en los ajustes del proyector, vuelve a «Añadir mando» y repite; '
                'este script no toca el adaptador.')
        return 16
    return None


def android_bond_precheck():
    """Diagnóstico de solo lectura del vínculo en el proyector, antes de tocar BlueZ."""
    token, text = bond_verdict(read_current_android_bond())
    say('ANDROID_BOND_BEFORE=' + token + ' ' + text)
    return token


def bond_label(state):
    return {10: 'NONE', 11: 'BONDING', 12: 'BONDED'}.get(state, 'UNKNOWN')


def remote_trial_command(remote_file, peer):
    if not valid_peer(peer):
        raise ValueError('PEER_INVALID')
    adv_no_cod = '1' if os.environ.get('XIAOMI_ADV_NO_COD') == '1' else '0'
    return ('XIAOMI_BLE_PEER=' + shlex.quote(peer) + ' XIAOMI_ADV_NO_COD=' + adv_no_cod
            + ' sh -c ' + shlex.quote(RUN) + ' trial ' + shlex.quote(remote_file))


def main():
    if '--preflight' in sys.argv:
        preflight()
        assert valid(b'000000') and not valid(b'12345') and not valid(b'12345x') and not valid(b'123456\n')
        say('VALIDATOR_OK')
        return 0
    preflight()
    if not valid_peer(PEER):
        say('PEER_INVALID')
        return 17
    if not projector_available():
        return 18
    bond_token = android_bond_precheck()
    status = gate_bond_state(bond_token, os.environ.get('XIAOMI_BT_RESTART') == '1')
    if status:
        return status
    attempted = False
    ui = False
    remote_file = ''
    proc = None
    deadline = None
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
        if not re.fullmatch(r'/mnt/data/xiaomi-local-pair\.[a-zA-Z0-9]{6}', remote_file):
            remote_file = ''
            raise RuntimeError('Ruta temporal inesperada.')
        remote_run = remote_trial_command(remote_file, PEER)
        # El asistente se abre SOLO cuando la Pi ya anuncia (GATT, agente y
        # Pairable listos). Abrirlo antes deja a Android lanzar createBond
        # contra un dispositivo que todavía no es conectable.
        since = android_clock()
        deadline = time.monotonic() + 170
        proc = sp.Popen([*TEMP, remote_run], stdin=sp.PIPE, stdout=sp.PIPE, stderr=sp.STDOUT, bufsize=0)
        pi_ok = False
        le_final = None
        le_final_known = False
        le_link_seen = False
        early = False
        early_status = {'busy': 0, 'fail': 0, 'terminal': 0, 'available': False}
        until = None
        for raw in pipe_lines(proc.stdout, deadline):
            line = raw.decode(errors='replace').rstrip('\r')
            if line == ADVERT_READY and not ui and proc.poll() is None:
                say(line)
                if not projector_available(timeout=min(10, remaining(deadline))):
                    return 18
                ui = True
                open_assistant(deadline)
                continue
            if line.split()[:2] == ['Device', PEER]:
                pi_ok = True
                say('PI_PAIRED_PEER')
            elif line.startswith(SHOW) or AGENT_LINE.fullmatch(line):
                say(line)
            if match := PAIR_WINDOW_FINAL.fullmatch(line):
                le_final_known = match[1] != 'unknown'
                le_final = int(match[1]) if le_final_known else None
            elif match := PAIR_WINDOW.fullmatch(line):
                if match[1] == 'unknown':
                    le_final_known = False
                    le_final = None
                else:
                    le_final = int(match[1])
            if LE_LINK.match(line):
                le_link_seen = True
            if line == 'LOCAL_PASSKEY_REQUIRED':
                deliver_passkey(proc, deadline)
            # Corte temprano: con el asistente ya abierto y `le_connections=0`,
            # Android emitió Status 1 (y luego el cooldown Status 4) y no
            # abrirá ninguna conexión LE; esperar los 150 s no aporta nada.
            if (ui and not early and proc.poll() is None
                    and 'NO_LE_ACTIVITY' in line
                    and (window := PAIR_WINDOW.fullmatch(line))
                    and window[1] == '0'):
                candidate = android_createbond_status(since, android_clock())
                if early_bond_rejection(candidate):
                    early = True
                    early_status = candidate
                    until = android_clock()
                    say(f'EARLY_BOND_REJECTED fail={candidate["fail"]} '
                        f'busy={candidate["busy"]} le_connections=0: se corta la ventana '
                        'en vez de esperar 150 s.')
                    proc.terminate()
                    drain_remote(proc, deadline)
                    break
        if early:
            rc = proc.returncode
            status = early_status
            le_final, le_final_known = 0, True
        else:
            rc = proc.wait(timeout=remaining(deadline))
            until = android_clock()
            status = android_createbond_status(since, until)
        android_native_bond_diag(since, until)
        busy, fail = status['busy'], status['fail']
        zero_le = le_final_known and le_final == 0 and not le_link_seen
        if zero_le and (busy or fail):
            if fail:
                say(f'ANDROID_STATUS1_FAIL busy={busy} fail={fail}: Status 1 (BT_STATUS_FAIL) '
                    f'rechazó createBond; {STATUS4_COOLDOWN}.')
            say('ANDROID_BT_STACK_BUSY_NEEDS_BT_RESTART')
            say('BT_RESTART_MANUAL_REQUIRED: desactiva y vuelve a activar Bluetooth '
                'en los ajustes del proyector y repite; el script no toca el adaptador.')
            return 19
        if busy:
            if not le_final_known:
                say(f'LE_ACTIVITY_UNKNOWN sin recuento LE final utilizable (busy={busy})')
                return 24
        if not ui:
            if busy == 0 and fail:
                say(f'ANDROID_CREATEBOND_FAIL_NO_BUSY fail={fail} terminal={status["terminal"]}: '
                    'createBond terminó con Status 1 (BT_STATUS_FAIL) sin abrir LE '
                    '(DevType != 2 BT_DEVICE_TYPE_BLE o fallo de '
                    'btm_sec_bond_by_transport/SMP_Pair/l2cble_init_direct_conn); '
                    'este caso no es ANUNCIO_NO_CONFIRMADO.')
                return 25
            say(f'ANUNCIO_NO_CONFIRMADO: el asistente no se abrió (salida={rc})')
            return 3
        android_bond = read_current_android_bond()
        projected = android_bond == 12
        ok = rc == 0 and pi_ok and projected
        say(f'VERIFICACIÓN: vínculo Pi={pi_ok}, vínculo Android={bond_label(android_bond)}, salida={rc}')
        if ok:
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
                android_bond = read_current_android_bond()
                projected = android_bond == 12
                say(phase + ' ANDROID vínculo actual=' + bond_label(android_bond))
        if not ok and busy == 0 and fail:
            say(f'ANDROID_CREATEBOND_FAIL_NO_BUSY fail={fail} terminal={status["terminal"]}: '
                'createBond terminó con Status 1 (BT_STATUS_FAIL) sin abrir LE '
                '(DevType != 2 BT_DEVICE_TYPE_BLE o fallo de '
                'btm_sec_bond_by_transport/SMP_Pair/l2cble_init_direct_conn); '
                'este caso no es ANUNCIO_NO_CONFIRMADO.')
            return 25
        return 0 if ok else 3
    finally:
        cleanup_trial(proc, attempted, remote_file,
                      deadline=deadline if proc is not None else None)


def revoke_temporary_access(remote_file):
    if port_open():
        clean_arg = 'sh -c ' + shlex.quote(CLEAN) + ' cleanup ' + shlex.quote(remote_file)
        cleanup = run([*TEMP, clean_arg], timeout=9, input=(KEY / 'haos-test.pub').read_bytes())
        if b'TEMP_AUTH_REMOVED' not in cleanup.stdout.splitlines():
            raise RuntimeError('No se confirmó la retirada de la autorización temporal.')
        # Dropbear puede cortar esta sesión al pararse. cleanup_trial comprueba el puerto.
        say('AUTORIZACIÓN TEMPORAL RETIRADA')


def report_final_state():
    state = run([*ADDON, 'bluetoothctl show; bluetoothctl devices Paired'], check=True).stdout
    for line in state.splitlines():
        if line.strip().startswith((b'Powered:', b'Pairable:', b'ActiveInstances:')):
            say('ESTADO FINAL ' + line.decode().strip())
    say('ESTADO FINAL VÍNCULO PI=' + str(any(
        line.split()[:2] == [b'Device', PEER.encode()] for line in state.splitlines())))


def verify_temporary_port_closed():
    end = time.monotonic() + 5
    while port_open():
        if time.monotonic() >= end:
            raise RuntimeError('SSH TEMPORAL ABIERTO')
        time.sleep(0.2)
    say('SSH TEMPORAL CERRADO')


def cleanup_trial(proc, attempted, remote_file, *, deadline=None):
    errors = []

    def step(label, action):
        try:
            action()
        except Exception as exc:
            errors.append((label, exc))

    if proc is not None:
        step('cerrar entrada', proc.stdin.close)
        # Matar solo el cliente SSH no para el Go remoto: dejarlo terminar su
        # ventana para que retire el anuncio (si no, el siguiente preflight
        # encuentra ActiveInstances != 0).
        if proc.poll() is None and deadline is not None:
            try:
                for _ in pipe_lines(proc.stdout, deadline):
                    pass
                proc.wait(timeout=remaining(deadline))
            except (OSError, ValueError, sp.TimeoutExpired):
                pass
        if proc.returncode is None:
            step('terminar proceso', proc.terminate)
            try:
                proc.wait(timeout=5)
            except Exception as exc:
                if not isinstance(exc, sp.TimeoutExpired):
                    errors.append(('esperar proceso', exc))
                step('forzar salida del proceso', proc.kill)
                step('recoger proceso', lambda: proc.wait(timeout=5))
        step('cerrar salida', proc.stdout.close)
    if attempted:
        step('revocar acceso temporal', lambda: revoke_temporary_access(remote_file))
        step('leer estado final de la Pi', report_final_state)
    if attempted:
        step('comprobar puerto 22222', verify_temporary_port_closed)
    if errors:
        details = ', '.join(f'{label} ({type(exc).__name__})' for label, exc in errors)
        raise RuntimeError('Limpieza incompleta: ' + details) from errors[0][1]


def cli():
    try:
        return main()
    except (sp.SubprocessError, OSError, ValueError, RuntimeError) as exc:
        say('ENSAYO INTERRUMPIDO: ' + type(exc).__name__ +
            (': ' + str(exc) if type(exc) is RuntimeError else ''))
        return 4


if __name__ == '__main__':
    sys.exit(cli())

"""Recorrido completo simulado del alta por PIN (offline, sin SSH/ADB reales).

Cubre el contrato funcional del lanzador alternativo: anuncia, abre «Añadir
mando» solo tras el anuncio, recibe LOCAL_PASSKEY_REQUIRED del agente Go, lee
el PIN con el comando ADB/uiautomator existente, lo entrega por stdin y solo
declara éxito cuando el vínculo actual de Android es BONDED. El PIN nunca se
imprime ni se escribe en disco.
"""
import contextlib
import io
import os
import subprocess as sp
import unittest
from unittest.mock import Mock, patch

from test_xiaomi_pair_safety import pairing

PEER = pairing.PEER
PIN = b'654321'
BONDED_DUMP = b'Bonded devices:\n  ' + pairing.PI.encode() + b' [ LE ] Pi\n'
UNBONDED_DUMP = b'Bonded devices:\n'


def run_flow(lines, *, dump=BONDED_DUMP, pin=PIN, pin_attempts=None, screen=None):
    proc = Mock()
    proc.poll.return_value = None
    proc.wait.return_value = 0
    writes = []

    def write(data):
        writes.append(data)

    proc.stdin.write.side_effect = write
    pins = list(pin_attempts) if pin_attempts is not None else [pin]
    pin_calls = {'n': 0}
    screen_calls = {'n': 0}

    def fake_run(args, **kwargs):
        last = args[-1]
        if last == pairing.REMOTE:
            return sp.CompletedProcess(args, 0, b'/mnt/data/xiaomi-local-pair.abcdef\n', b'')
        if last == pairing.FOREGROUND:
            return sp.CompletedProcess(
                args, 0,
                b'mResumedActivity: ActivityRecord{abcdef u0 com.google.android.leanbacklauncher/.Launcher t1}\n',
                b'')
        if last == '+%m-%d_%H:%M:%S':
            return sp.CompletedProcess(args, 0, b'11-28_18:27:36\n', b'')
        if last == pairing.PIN_COMMAND:
            pin_calls['n'] += 1
            value = pins.pop(0) if pins else None
            return sp.CompletedProcess(args, 0, (value + b'\n') if value else b'', b'')
        if last == 'dumpsys bluetooth_manager':
            return sp.CompletedProcess(args, 0, dump, b'')
        if last == pairing.CREATEBOND_LOG:
            return sp.CompletedProcess(args, 0, b'', b'')
        if last.startswith('bluetoothctl info'):
            return sp.CompletedProcess(args, 0, b'Bonded: yes\nConnected: yes\n', b'')
        if last.startswith('bluetoothctl --timeout'):
            return sp.CompletedProcess(args, 0, b'Disconnection successful\n', b'')
        return sp.CompletedProcess(args, 0, b'', b'')

    def fake_screen(deadline=None):
        screen_calls['n'] += 1
        return screen.pop(0) if screen else None

    extra = {}
    if screen is not None:
        extra['screen'] = patch.object(pairing, 'screen_pin', side_effect=fake_screen)
    with (patch.object(pairing, 'preflight'),
          patch.object(pairing, 'android_bond_precheck', return_value='NONE'),
          patch.object(pairing, 'BINARY', Mock()),
          patch.object(pairing, 'port_open', return_value=True),
          patch.object(pairing, 'run', side_effect=fake_run) as run,
          patch.object(pairing.sp, 'Popen', return_value=proc) as popen,
          patch.object(pairing, 'pipe_lines', return_value=iter(lines)),
          patch.object(pairing, 'open_assistant') as assistant,
          patch.object(pairing.time, 'sleep'),
          patch.object(pairing, 'cleanup_trial'),
          extra.get('screen', contextlib.nullcontext()),
          contextlib.redirect_stdout(io.StringIO()) as out):
        result = pairing.main()
    return result, out.getvalue(), writes, pin_calls['n'] + screen_calls['n'], assistant.call_count, popen, proc, run


class FullPinRouteTests(unittest.TestCase):
    def test_advertise_assistant_read_pin_deliver_and_bond(self):
        lines = [
            pairing.ADVERT_READY.encode(),
            b'AGENT_READY KeyboardOnly',
            b'AGENT_REQUEST_PASSKEY peer_match=true',
            b'LOCAL_PASSKEY_REQUIRED',
            b'LOCAL_PASSKEY_SUBMITTED',
            b'PAIR_COMMISSION_BOND observed_bond=true',
            b'Device ' + PEER.encode(),
            b'PAIR_WINDOW_FINAL elapsed_s=150 le_connections=1',
        ]
        result, output, writes, pin_calls, assistant_calls, popen, proc, run = run_flow(lines)

        self.assertEqual(result, 0, output)
        self.assertEqual(writes, [PIN + b'\n'])
        self.assertEqual(pin_calls, 1)
        self.assertEqual(assistant_calls, 1)
        self.assertIn('PIN_LEIDO_DE_PANTALLA (no se muestra)', output)
        self.assertIn('PAIR_COMMISSION_BOND observed_bond=true', output)
        self.assertNotIn(PIN.decode(), output)
        proc.stdin.close.assert_not_called()
        # El asistente se abre después de lanzar el proceso remoto, nunca antes.
        self.assertLess(popen.call_count, 2)
        remote = [c.args[0] for c in run.call_args_list if c.args[0] and c.args[0][-1] == pairing.REMOTE]
        self.assertEqual(len(remote), 1)
        command = remote[0][-1]
        self.assertNotIn('--commission', command)
        self.assertNotIn('--mode daemon', command)

    def test_pin_retry_is_delivered_on_the_second_request(self):
        lines = [
            pairing.ADVERT_READY.encode(),
            b'LOCAL_PASSKEY_REQUIRED',
            b'LOCAL_PASSKEY_REQUIRED',
            b'Device ' + PEER.encode(),
        ]
        result, output, writes, pin_calls, _, _, proc, _ = run_flow(
            lines, screen=[None, PIN])
        self.assertEqual(result, 0, output)
        self.assertEqual(pin_calls, 2)
        self.assertEqual(writes, [PIN + b'\n'], 'solo se entrega el PIN cuando existe')
        self.assertIn('PIN_NO_ENCONTRADO_EN_PANTALLA', output)
        self.assertNotIn(PIN.decode(), output)
        proc.stdin.close.assert_not_called()

    def test_a_bond_that_is_not_current_does_not_count_as_success(self):
        lines = [
            pairing.ADVERT_READY.encode(),
            b'LOCAL_PASSKEY_REQUIRED',
            b'PAIR_WINDOW_FINAL elapsed_s=150 le_connections=1',
        ]
        result, output, writes, _, _, _, _, _ = run_flow(lines, dump=UNBONDED_DUMP)
        self.assertNotEqual(result, 0)
        self.assertEqual(writes, [PIN + b'\n'])
        self.assertIn('vínculo Android=UNKNOWN', output)


class LauncherContractTests(unittest.TestCase):
    def test_remote_pair_command_is_the_pin_route_without_extra_listeners(self):
        self.assertIn('$p" --mode pair', pairing.RUN)
        self.assertIn('timeout -k 2s 165s', pairing.RUN)
        self.assertNotIn('--commission', pairing.RUN)
        self.assertNotIn('--api', pairing.RUN)
        self.assertNotIn('--adb-target', pairing.RUN)
        self.assertIn('Pairable: yes', pairing.RUN)

    def test_delivery_uses_the_existing_screen_reader_and_never_closes_stdin_early(self):
        import inspect
        source = inspect.getsource(pairing.deliver_passkey)
        self.assertIn('screen_pin(', source)
        self.assertIn('proc.stdin.write(', source)
        self.assertNotIn('stdin.close', source)
        main = inspect.getsource(pairing.main)
        self.assertIn('deliver_passkey(proc, deadline)', main)
        self.assertNotIn('proc.stdin.close()', main)
        self.assertGreaterEqual(pairing.PIN_READ_SECONDS, 40)


if __name__ == '__main__':
    unittest.main()

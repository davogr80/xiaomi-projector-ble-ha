import contextlib
import importlib.util
import io
import os
from pathlib import Path
import re
import subprocess as sp
import tempfile
import time
from types import SimpleNamespace
import unittest
from unittest.mock import MagicMock, Mock, patch

from test_xiaomi_pair_safety import pairing


def trial_run(case, lines, current_dump, *, poll=None, activities=None, callbacks=b'',
              dates=None):
    proc = Mock()
    proc.poll.return_value = poll
    proc.wait.return_value = 0
    replies = {
        pairing.REMOTE: b'/mnt/data/xiaomi-local-pair.abcdef\n',
        'dumpsys bluetooth_manager': current_dump,
        pairing.CREATEBOND_LOG: callbacks,
    }
    dates = list(dates if dates is not None else [
        b'11-28_18:27:36\n', b'11-28_18:27:45\n'])

    def next_date():
        # Desde el corte temprano el guion lee el reloj Android más
        # veces; el último valor se repite en vez de agotar el iterador.
        return dates.pop(0) if len(dates) > 1 else dates[0]
    launcher = b'com.google.android.leanbacklauncher/.Launcher'
    activities = iter(activities if activities is not None else [launcher, launcher])

    def fake_run(args, **kwargs):
        if args[-1] == pairing.FOREGROUND:
            activity = next(activities)
            reply = b'mResumedActivity: ActivityRecord{abcdef u0 ' + activity + b' t1}\n'
            return sp.CompletedProcess(args, 0, reply, b'')
        if args[-1] == '+%m-%d_%H:%M:%S':
            return sp.CompletedProcess(args, 0, next_date(), b'')
        if args[-1] == 'dumpsys bluetooth_manager':
            proc.wait.assert_called_once()
        return sp.CompletedProcess(args, 0, replies.get(args[-1], b''), b'')

    with (patch.object(pairing, 'preflight'),
          patch.object(pairing, 'android_bond_precheck', return_value='NONE'),
          patch.object(pairing, 'BINARY', Mock()),
          patch.object(pairing, 'port_open', return_value=True),
          patch.object(pairing, 'run', side_effect=fake_run) as run,
          patch.object(pairing.sp, 'Popen', return_value=proc),
          patch.object(pairing, 'pipe_lines', return_value=iter(lines)),
          patch.object(pairing, 'open_assistant') as assistant,
          patch.object(pairing.time, 'sleep'),
          patch.object(pairing, 'cleanup_trial'),
          contextlib.redirect_stdout(io.StringIO()) as out):
        result = pairing.main()
    case.output = out.getvalue()
    case.commands = [call.args[0][-1] for call in run.call_args_list]
    return result, assistant.call_count


class TrialTests(unittest.TestCase):
    def run_trial(self, *args, **kwargs):
        return trial_run(self, *args, **kwargs)

    def test_launchers_never_send_keyevents(self):
        for launcher in (Path(pairing.__file__), WRAPPER):
            if launcher == WRAPPER and not launcher.is_file():
                continue
            with self.subTest(launcher=launcher):
                self.assertNotIn('keyevent', launcher.read_text().lower())

    def test_silent_open_pipe_with_partial_line_obeys_deadline(self):
        read, write = os.pipe()
        with os.fdopen(read, 'rb') as pipe, os.fdopen(write, 'wb', buffering=0) as writer:
            writer.write(b'complete\npartial')
            lines = pairing.pipe_lines(pipe, time.monotonic() + 0.05)
            self.assertEqual(next(lines), b'complete')
            with self.assertRaises(TimeoutError):
                next(lines)

    def test_eof_preserves_partial_line(self):
        read, write = os.pipe()
        with os.fdopen(read, 'rb') as pipe:
            with os.fdopen(write, 'wb') as writer:
                writer.write(b'complete\npartial')
            self.assertEqual(list(pairing.pipe_lines(pipe, time.monotonic() + 1)),
                             [b'complete', b'partial'])

    def test_cleanup_accumulates_failures_and_reaps_after_terminate_timeout(self):
        proc = Mock(returncode=None)
        proc.stdin.close.side_effect = BrokenPipeError
        proc.wait.side_effect = [sp.TimeoutExpired('fake', 5), 0]
        with (patch.object(pairing, 'revoke_temporary_access', side_effect=OSError) as revoke,
              patch.object(pairing, 'report_final_state') as report,
              patch.object(pairing, 'run') as run,
              patch.object(pairing, 'port_open', return_value=True),
              patch.object(pairing.time, 'monotonic', side_effect=[0, 5])):
            with self.assertRaisesRegex(RuntimeError, 'cerrar entrada.*revocar acceso.*22222'):
                pairing.cleanup_trial(proc, True, '/tmp/fake')
        proc.terminate.assert_called_once()
        proc.kill.assert_called_once()
        self.assertEqual(proc.wait.call_count, 2)
        proc.stdout.close.assert_called_once()
        revoke.assert_called_once_with('/tmp/fake')
        report.assert_called_once()
        run.assert_not_called()

    def test_cleanup_accepts_dropbear_exit_only_with_marker_and_closed_port(self):
        for rc, output, still_open, error in (
            (255, b'TEMP_AUTH_REMOVED\n', False, None),
            (42, b'TEMP_AUTH_REMOVED\r\n', False, None),
            (255, b'no TEMP_AUTH_REMOVED\n', False, 'revocar acceso temporal'),
            (255, b'TEMP_AUTH_REMOVED\n', True, 'comprobar puerto 22222'),
        ):
            with (self.subTest(rc=rc, output=output, still_open=still_open),
                  patch.object(pairing, 'port_open', side_effect=[True, still_open]),
                  patch.object(pairing.time, 'monotonic', side_effect=[0, 5]),
                  patch.object(pairing, 'KEY', MagicMock()),
                  patch.object(pairing, 'run', return_value=sp.CompletedProcess([], rc, output, b'')) as run,
                  patch.object(pairing, 'report_final_state'),
                  contextlib.redirect_stdout(io.StringIO())):
                if error:
                    with self.assertRaisesRegex(RuntimeError, error):
                        pairing.cleanup_trial(None, True, '/tmp/fake')
                else:
                    pairing.cleanup_trial(None, True, '/tmp/fake')
                run.assert_called_once()

    def test_cleanup_shell_revokes_key_when_pairable_off_fails(self):
        with tempfile.TemporaryDirectory() as directory:
            base = Path(directory)
            keys = base / 'authorized_keys'
            other = 'ssh-ed25519 OTHER key\n'
            keys.write_text('ssh-ed25519 TEMP old-comment\n' + other)
            for name, script in {'bluetoothctl': 'exit 1',
                                 'systemctl': 'echo service-stop'}.items():
                executable = base / name
                executable.write_text('#!/bin/sh\n' + script + '\n')
                executable.chmod(0o700)
            result = sp.run(
                ['/bin/sh', '-c', pairing.CLEAN.replace('/root/.ssh/authorized_keys', str(keys))],
                env={**os.environ, 'PATH': directory + os.pathsep + os.environ['PATH']},
                input=b'ssh-ed25519 TEMP new-comment\n', capture_output=True, timeout=5)
            self.assertEqual((result.returncode, result.stdout),
                             (1, b'TEMP_AUTH_REMOVED\nservice-stop\n'))
            self.assertEqual(keys.read_text(), other)

    def run_trial(self, lines, current_dump, *, poll=None, activities=None, callbacks=b'',
                  dates=None):
        proc = Mock()
        proc.poll.return_value = poll
        proc.wait.return_value = 0
        replies = {
            pairing.REMOTE: b'/mnt/data/xiaomi-local-pair.abcdef\n',
            'dumpsys bluetooth_manager': current_dump,
            pairing.CREATEBOND_LOG: callbacks,
        }
        dates = list(dates if dates is not None else [
            b'11-28_18:27:36\n', b'11-28_18:27:45\n'])

        def next_date():
            # Desde el corte temprano el guion lee el reloj Android más
            # veces; el último valor se repite en vez de agotar el iterador.
            return dates.pop(0) if len(dates) > 1 else dates[0]
        launcher = b'com.google.android.leanbacklauncher/.Launcher'
        activities = iter(activities if activities is not None else [launcher, launcher])

        def fake_run(args, **kwargs):
            if args[-1] == pairing.FOREGROUND:
                activity = next(activities)
                reply = b'mResumedActivity: ActivityRecord{abcdef u0 ' + activity + b' t1}\n'
                return sp.CompletedProcess(args, 0, reply, b'')
            if args[-1] == '+%m-%d_%H:%M:%S':
                return sp.CompletedProcess(args, 0, next_date(), b'')
            if args[-1] == 'dumpsys bluetooth_manager':
                proc.wait.assert_called_once()
            return sp.CompletedProcess(args, 0, replies.get(args[-1], b''), b'')

        with (patch.object(pairing, 'preflight'),
              patch.object(pairing, 'android_bond_precheck', return_value='NONE'),
              patch.object(pairing, 'BINARY', Mock()),
              patch.object(pairing, 'port_open', return_value=True),
              patch.object(pairing, 'run', side_effect=fake_run) as run,
              patch.object(pairing.sp, 'Popen', return_value=proc),
              patch.object(pairing, 'pipe_lines', return_value=iter(lines)),
              patch.object(pairing, 'open_assistant') as assistant,
              patch.object(pairing.time, 'sleep'),
              patch.object(pairing, 'cleanup_trial'),
              contextlib.redirect_stdout(io.StringIO()) as out):
            result = pairing.main()
        self.output = out.getvalue()
        self.commands = [call.args[0][-1] for call in run.call_args_list]
        return result, assistant.call_count

    def test_foreground_playback_exits_before_mutating_either_device(self):
        self.assertEqual(self.run_trial([], b'', activities=[b'com.video/.Player']), (18, 0))
        self.assertEqual(self.commands, [pairing.FOREGROUND])
        self.assertIn('PROJECTOR_BUSY_USER_WATCHING', self.output)

    def test_foreground_is_rechecked_when_advertising_is_ready(self):
        screens = [b'com.xiaomi.mitv.settings/.bluetooth.AddRemoteActivity', b'com.video/.Player']
        self.assertEqual(self.run_trial([pairing.ADVERT_READY.encode()], b'', activities=screens), (18, 0))
        self.assertEqual(self.commands.count(pairing.FOREGROUND), 2)
        self.assertIn('PROJECTOR_BUSY_USER_WATCHING', self.output)

    def test_busy_without_le_connections_exits_19_and_counts_only_current_pi(self):
        callbacks = b''.join(
            f'11-28 {when}  4528  4771 I BondStateMachine: bondStateChangeCallback: '
            f'Status: {status} Address: {address} newState: {state}\n'.encode()
            for when, status, address, state in (
                ('18:27:35.999', 4, pairing.PI, 0),
                ('18:27:36.844', 0, pairing.PI, 1),
                ('18:27:36.848', 4, pairing.PI.lower(), 0),
                ('18:27:36.848', 1, pairing.PI, 0),
                ('18:27:37.123', 4, 'AA:BB:CC:DD:EE:99', 0),
            )
        )
        ready = pairing.ADVERT_READY.encode()
        no_le = b'PAIR_WINDOW elapsed_s=30 le_connections=0 NO_LE_ACTIVITY'
        no_le_final = b'PAIR_WINDOW_FINAL elapsed_s=150 le_connections=0 NO_LE_ACTIVITY'
        self.assertEqual(self.run_trial([ready, no_le, no_le_final], b'', callbacks=callbacks), (19, 1))
        self.assertIn('ANDROID_CREATEBOND_STATUS busy=1 fail=1 terminal=3 duplicates=0', self.output)
        self.assertIn('ANDROID_BT_STACK_BUSY_NEEDS_BT_RESTART', self.output)
        self.assertIn('BT_RESTART_MANUAL_REQUIRED', self.output)
        self.assertIn("| grep 'bondStateChangeCallback' | grep -Eiv 'ssp|passkey|pin'",
                      pairing.CREATEBOND_LOG)
        le = b'PAIR_WINDOW elapsed_s=45 le_connections=1'
        le_final = b'PAIR_WINDOW_FINAL elapsed_s=150 le_connections=1'
        self.assertEqual(self.run_trial([ready, no_le, le, le_final], b'', callbacks=callbacks), (3, 1))
        self.assertNotIn('ANDROID_BT_STACK_BUSY_NEEDS_BT_RESTART', self.output)
        late_link = b'LINK 1795886860123 CONNECTED handle=0x0042'
        self.assertEqual(self.run_trial([ready, no_le, no_le_final, late_link], b'', callbacks=callbacks), (3, 1))
        self.assertNotIn('ANDROID_BT_STACK_BUSY_NEEDS_BT_RESTART', self.output)

    def test_busy_without_pair_window_reports_unknown_activity(self):
        callbacks = (f'11-28 18:27:36.844  4528  4771 I BondStateMachine: '
                     f'bondStateChangeCallback: Status: 4 Address: {pairing.PI} newState: 0\n').encode()
        self.assertEqual(self.run_trial([pairing.ADVERT_READY.encode()], b'',
                                        callbacks=callbacks), (24, 1))
        self.assertIn('ANDROID_CREATEBOND_STATUS busy=1', self.output)
        self.assertIn('LE_ACTIVITY_UNKNOWN', self.output)
        self.assertNotIn('ANDROID_BT_STACK_BUSY_NEEDS_BT_RESTART', self.output)

    def test_assistant_requires_ready_line_and_live_process(self):
        ready = pairing.ADVERT_READY.encode()
        self.assertEqual(self.run_trial([ready + b' extra'], b''), (3, 0))
        self.assertEqual(self.run_trial([ready], b'', poll=0), (3, 0))

    def test_current_bond_is_read_after_exit_and_historical_bond_is_insufficient(self):
        lines = [pairing.ADVERT_READY.encode(), b'Device ' + pairing.PEER.encode()]
        address = pairing.PI.encode()
        history = b'Bond events:\n  ' + address + b' bondState=12\n'
        self.assertEqual(self.run_trial(lines, history), (3, 1))
        self.assertIn('vínculo Android=UNKNOWN', self.output)
        current = b'Bonded devices:\n  ' + address + b' [ LE ] Pi\n'
        self.assertEqual(self.run_trial(lines, current), (0, 1))
        self.assertIn('vínculo Android=BONDED', self.output)


class CreateBondCounterTests(unittest.TestCase):
    """Ventana, CRLF y duplicados del contador de callbacks (sin dispositivos)."""

    START = '11-28 18:27:36.000'
    END = '11-28 18:27:40.000'

    def count(self, output, start=START, end=END):
        with (patch.object(pairing, 'run',
                           return_value=sp.CompletedProcess([], 0, output, b'')),
              contextlib.redirect_stdout(io.StringIO()) as out):
            result = pairing.android_createbond_status(start, end)
        self.output = out.getvalue()
        return result

    @staticmethod
    def line(when, status, address=None, state=0, eol='\n', day='11-28'):
        return (f'{day} {when}  4528  4771 I BondStateMachine: bondStateChangeCallback: '
                f'Status: {status} Address: {address or pairing.PI} newState: {state}{eol}')

    def test_crlf_and_identical_lines_are_deduplicated_not_counted_as_attempts(self):
        callback = self.line('18:27:37.100', 4, eol='\r\n')
        output = (callback * 2 + self.line('18:27:37.200', 1, eol='\r\n')).encode()
        result = self.count(output)
        self.assertEqual((result['busy'], result['fail'], result['terminal'],
                          result['duplicates']), (1, 1, 2, 1))
        self.assertIn('terminal=2', self.output)
        self.assertIn('duplicates=1', self.output)

    def test_window_limits_are_inclusive_on_the_android_clock(self):
        output = ''.join((
            self.line('18:27:35.999', 4),
            self.line('18:27:36.000', 4),
            self.line('18:27:40.000', 1),
            self.line('18:27:40.001', 1),
        )).encode()
        result = self.count(output)
        self.assertEqual((result['terminal'], result['busy'], result['fail']),
                         (2, 1, 1))
        self.assertIn('window=11-28 18:27:36.000..11-28 18:27:40.000', self.output)

    def test_window_wraps_at_midnight(self):
        output = self.line('00:00:01.000', 4, day='12-01').encode()
        result = self.count(output, start='11-30 23:59:59.000',
                            end='12-01 00:00:10.000')
        self.assertEqual(result['terminal'], 1)

    def test_bond_state_echo_is_reported_but_never_counted_as_failure(self):
        result = self.count(self.line('18:27:37.500', 12).encode())
        self.assertEqual((result['terminal'], result['fail'], result['state_echo']),
                         (0, 0, 1))

    def test_metadata_carries_no_raw_address_or_log_payload(self):
        self.count(self.line('18:27:37.100', 4).encode())
        self.assertNotIn(pairing.PI, self.output)
        self.assertNotIn('Status:', self.output)
        self.assertIn('ANDROID_CREATEBOND_STATUS busy=1 fail=0 terminal=1', self.output)

    def test_unreadable_android_clock_is_unavailable_not_zero(self):
        with (patch.object(pairing, 'run') as run,
              contextlib.redirect_stdout(io.StringIO()) as out):
            result = pairing.android_createbond_status(None, None)
        run.assert_not_called()
        self.assertFalse(result['available'])
        self.assertIsNone(result['busy'])
        self.assertIn('unavailable=NO_ANDROID_CLOCK', out.getvalue())

    def test_fail_without_busy_is_distinct_from_unconfirmed_advertisement(self):
        callbacks = self.line('18:27:37.100', 1).encode()
        self.assertEqual(trial_run(self, [], b'', callbacks=callbacks), (25, 0))
        self.assertIn('ANDROID_CREATEBOND_FAIL_NO_BUSY', self.output)
        self.assertIn('no es ANUNCIO_NO_CONFIRMADO', self.output)
        self.assertNotIn('ANUNCIO_NO_CONFIRMADO:', self.output)

    def test_missing_final_count_is_unknown_not_zero(self):
        ready = pairing.ADVERT_READY.encode()
        no_le = b'PAIR_WINDOW elapsed_s=30 le_connections=0 NO_LE_ACTIVITY'
        callbacks = self.line('18:27:37.100', 4).encode()
        self.assertEqual(trial_run(self, [ready, no_le], b'',
                                   callbacks=callbacks), (24, 1))
        self.assertIn('sin recuento LE final utilizable', self.output)
        unknown = b'PAIR_WINDOW_FINAL elapsed_s=150 le_connections=unknown LE_COUNT_UNOBSERVED'
        self.assertEqual(trial_run(self, [ready, no_le, unknown], b'',
                                   callbacks=callbacks), (24, 1))
        self.assertNotIn('ANDROID_BT_STACK_BUSY_NEEDS_BT_RESTART', self.output)


class ScreenPinRetryTests(unittest.TestCase):
    def test_transport_failure_is_retried_not_fatal(self):
        ok = sp.CompletedProcess([], 0, b'123456\n', b'')
        with (patch.object(pairing, 'run', side_effect=[RuntimeError('HA'), sp.TimeoutExpired('x', 1), ok]) as run,
              patch.object(pairing.time, 'sleep')):
            self.assertEqual(pairing.screen_pin(time.monotonic() + 30), b'123456')
        self.assertEqual(run.call_count, 3)


class CurrentBondTests(unittest.TestCase):
    """Only the dumpsys snapshot may answer "is the peer bonded now?"."""

    def read(self, dump, commands):
        def fake_run(args, **kwargs):
            commands.append(args[-1])
            return sp.CompletedProcess(args, 0, dump, b'')

        with patch.object(pairing, 'run', side_effect=fake_run):
            return pairing.read_current_android_bond()

    def test_current_dumpsys_bond_is_reported(self):
        commands = []
        state = self.read(b'Bonded devices:\n  ' + pairing.PI.encode() + b' [ LE ] Pi\n', commands)
        self.assertEqual(state, 12)
        self.assertEqual(commands, ['dumpsys bluetooth_manager'])

    def test_old_logcat_transition_is_not_current_state(self):
        commands = []
        log = (b'11-28 17:00:00.100 1 2 D BondStateMachine: OldState: 11 NewState: 12 '
               + pairing.PI.encode() + b'\n')
        self.assertIsNone(self.read(log, commands))
        self.assertEqual(commands, ['dumpsys bluetooth_manager'])
        self.assertIsNone(self.read(b'', commands))
        self.assertEqual(commands, ['dumpsys bluetooth_manager'] * 2)

    def test_createbond_filter_still_runs_on_projector_and_excludes_passkey(self):
        self.assertIn("grep 'bondStateChangeCallback'", pairing.CREATEBOND_LOG)
        self.assertIn("grep -Eiv 'ssp|passkey|pin'", pairing.CREATEBOND_LOG)
        self.assertNotIn('NewState', pairing.CREATEBOND_LOG)


class NativeBondDiagTests(unittest.TestCase):
    """Motivos nativos del Status: 1: solo contadores, nunca líneas crudas."""

    START = '11-28 18:27:36.000'
    END = '11-28 18:27:40.000'

    def count(self, output, start=START, end=END):
        with (patch.object(pairing, 'run',
                           return_value=sp.CompletedProcess([], 0, output, b'')),
              contextlib.redirect_stdout(io.StringIO()) as out):
            result = pairing.android_native_bond_diag(start, end)
        self.output = out.getvalue()
        return result

    @staticmethod
    def line(when, tag, message):
        return f'11-28 {when}  4528  4771 E {tag}: {message}\n'

    def test_known_native_reasons_are_counted_by_category(self):
        output = ''.join((
            self.line('18:27:36.100', 'bt-btm', 'btm_sec_bond_by_transport: already busy in state: 4'),
            self.line('18:27:36.200', 'bt-btif', 'initate direct connection fail, topology limitation'),
            self.line('18:27:36.300', 'bt-l2cap', 'l2cble_init_direct_conn: no resources'),
            self.line('18:27:36.400', 'bt-btif', 'hh_connect done'),
            self.line('18:27:36.500', 'BTIF_STORAGE', 'is_xiaomi_rc found for remote'),
            self.line('18:27:36.600', 'bt-btif', 'the unbond&bond time should be larger than=3'),
        ))
        result = self.count(output.encode())
        self.assertEqual({name: result[name] for name, _ in pairing.NATIVE_BOND_REASONS},
                         {'already_busy': 1, 'topology_limitation': 1, 'no_resources': 1,
                          'hh_connect': 1, 'xiaomi_rc_found': 1, 'unbond_cooldown': 1})
        self.assertIn('NATIVE_BOND_DIAG already_busy=1 topology_limitation=1 no_resources=1 '
                      'hh_connect=1 xiaomi_rc_found=1 unbond_cooldown=1', self.output)

    def test_no_raw_line_mac_or_pairing_material_survives(self):
        output = ''.join((
            self.line('18:27:36.100', 'bt-btif',
                      'ssp passkey 123456 for ' + pairing.PI),
            self.line('18:27:36.200', 'bt-btif', 'pin key material 654321 already busy'),
            self.line('18:27:35.000', 'bt-btm', 'already busy in state: 2'),
        ))
        result = self.count(output.encode())
        self.assertEqual(sum(result[name] for name, _ in pairing.NATIVE_BOND_REASONS), 0)
        for secret in (pairing.PI, pairing.PEER, '123456', '654321',
                       'already busy', 'bt-btif', 'ssp'):
            self.assertNotIn(secret, self.output)
        self.assertIn('NATIVE_BOND_DIAG already_busy=0', self.output)

    def test_filter_runs_on_the_projector_and_excludes_pairing_material(self):
        self.assertIn("grep -E 'bt-btm|bt-l2cap|bt-btif|BTIF_STORAGE'",
                      pairing.NATIVE_BOND_DIAG_LOG)
        self.assertIn("grep -Eiv 'ssp|passkey|pin|key'", pairing.NATIVE_BOND_DIAG_LOG)

    def test_unreadable_android_clock_is_unavailable_not_zero(self):
        with (patch.object(pairing, 'run') as run,
              contextlib.redirect_stdout(io.StringIO()) as out):
            result = pairing.android_native_bond_diag(None, None)
        run.assert_not_called()
        self.assertFalse(result['available'])
        self.assertIn('NATIVE_BOND_DIAG unavailable=NO_ANDROID_CLOCK', out.getvalue())


class EarlyStopTests(unittest.TestCase):
    """Corte limpio al primer PAIR_WINDOW sin LE y createBond ya rechazado."""

    NO_LE = b'PAIR_WINDOW elapsed_s=15 le_connections=0 NO_LE_ACTIVITY'

    def callback(self, when, status):
        return (f'11-28 {when}  4528  4771 I BondStateMachine: bondStateChangeCallback: '
                f'Status: {status} Address: {pairing.PI} newState: 0\n').encode()

    def run_early(self, callbacks, lines, drain_lines=(), extra=()):
        proc = Mock()
        proc.poll.return_value = None
        proc.returncode = 0
        proc.wait.return_value = 0
        dates = ['11-28_18:27:36', '11-28_18:27:52', '11-28_18:27:52']

        def next_date():
            return (dates.pop(0) if len(dates) > 1 else dates[0]).encode() + b'\n'

        def fake_run(args, **kwargs):
            last = args[-1]
            if last == pairing.FOREGROUND:
                return sp.CompletedProcess(args, 0, b'mResumedActivity: ActivityRecord{abcdef u0 '
                                           b'com.google.android.leanbacklauncher/.Launcher t1}\n', b'')
            if last == '+%m-%d_%H:%M:%S':
                return sp.CompletedProcess(args, 0, next_date(), b'')
            if last == pairing.REMOTE:
                return sp.CompletedProcess(args, 0, b'/mnt/data/xiaomi-local-pair.abcdef\n', b'')
            if last == pairing.CREATEBOND_LOG:
                return sp.CompletedProcess(args, 0, callbacks, b'')
            if 'cleanup' in last:
                return sp.CompletedProcess(args, 0, b'TEMP_AUTH_REMOVED\n', b'')
            if 'bluetoothctl show' in last:
                return sp.CompletedProcess(
                    args, 0, b'Powered: yes\nPairable: no\nActiveInstances: 0x00 (0)\n', b'')
            return sp.CompletedProcess(args, 0, b'', b'')

        pipes = Mock(side_effect=[iter(lines), iter(drain_lines), iter([]), iter([])])
        keys = Path(tempfile.mkdtemp())
        (keys / 'haos-test.pub').write_text('ssh-ed25519 FAKE test\n')
        with (patch.object(pairing, 'KEY', keys),
              patch.object(pairing, 'preflight'),
              patch.object(pairing, 'android_bond_precheck', return_value='NONE'),
              patch.object(pairing, 'BINARY', Mock()),
              patch.object(pairing, 'port_open',
                           side_effect=[True, True] + [False] * 6),
              patch.object(pairing, 'run', side_effect=fake_run) as run,
              patch.object(pairing.sp, 'Popen', return_value=proc),
              patch.object(pairing, 'pipe_lines', pipes),
              patch.object(pairing, 'open_assistant'),
              patch.object(pairing.time, 'sleep'),
              contextlib.redirect_stdout(io.StringIO()) as out):
            result = pairing.main()
        self.output = out.getvalue()
        self.commands = [call.args[0][-1] for call in run.call_args_list]
        self.proc = proc
        self.pipes = pipes
        return result

    def test_first_pair_window_stops_remote_and_runs_full_ssh_cleanup(self):
        callbacks = b''.join((self.callback('18:27:36.000', 1),
                              self.callback('18:27:36.500', 1),
                              self.callback('18:27:36.900', 4)))
        lines = [pairing.ADVERT_READY.encode(), self.NO_LE,
                 b'PAIR_WINDOW_FINAL elapsed_s=150 le_connections=0 NO_LE_ACTIVITY']
        result = self.run_early(callbacks, lines,
                                drain_lines=[b'Anuncio retirado (MGMT)', b'Pairable: no'])
        self.assertEqual(result, 19, self.output)
        self.assertIn('EARLY_BOND_REJECTED fail=2 busy=1 le_connections=0', self.output)
        self.assertIn('ANDROID_STATUS1_FAIL', self.output)
        self.assertIn('cooldown 2 s', self.output)
        self.assertIn('BT_RESTART_MANUAL_REQUIRED', self.output)
        self.assertNotIn('PAIR_WINDOW_FINAL', self.output, 'no se agotaron los 150 s')
        # SIGTERM al proceso remoto y drenaje de su salida hasta el cierre.
        self.proc.terminate.assert_called_once()
        self.assertGreaterEqual(self.pipes.call_count, 2)
        self.assertIn('Anuncio retirado (MGMT)', self.output)
        # Limpieza SSH completa: revocación de la clave, Pairable off y estado final.
        self.assertTrue(any('cleanup' in c for c in self.commands), self.commands)
        self.assertIn('AUTORIZACIÓN TEMPORAL RETIRADA', self.output)
        self.assertIn('ESTADO FINAL', self.output)
        self.assertIn('SSH TEMPORAL CERRADO', self.output)

    def test_single_failure_does_not_cut_the_window_short(self):
        callbacks = b''.join((self.callback('18:27:36.000', 1),
                              self.callback('18:27:36.900', 4)))
        lines = [pairing.ADVERT_READY.encode(), self.NO_LE,
                 b'PAIR_WINDOW_FINAL elapsed_s=150 le_connections=0 NO_LE_ACTIVITY']
        result = self.run_early(callbacks, lines)
        self.assertEqual(result, 19, self.output)
        self.assertNotIn('EARLY_BOND_REJECTED', self.output)
        self.proc.terminate.assert_not_called()


WRAPPER = Path.home() / '.hermes/cache/scratch/xiaomi_pair_via_ha.py'


@unittest.skipUnless(WRAPPER.is_file(), 'El wrapper de HA es externo al repositorio.')
class HAWrapperTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        spec = importlib.util.spec_from_file_location('xiaomi_pair_via_ha', WRAPPER)
        cls.module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(cls.module)

    def test_exit_code_from_shell_including_empty_response_and_check(self):
        transport = self.module.HAADB('fake', pairing)
        response = None

        def send(command, _deadline):
            nonlocal response
            response = sp.run(['/bin/sh', '-c', command], capture_output=True,
                              check=True, timeout=5).stdout.decode().strip()

        with (patch.object(transport, 'send', side_effect=send),
              patch.object(transport, 'wait_response',
                           side_effect=lambda pattern, _: pattern.fullmatch(response))):
            args = [*pairing.ADB, 'shell', 'exit 23']
            result = transport(args)
            self.assertEqual((result.returncode, result.stdout), (23, b''))
            with self.assertRaises(sp.CalledProcessError) as exc:
                transport(args, check=True)
            self.assertEqual(exc.exception.returncode, 23)

    def test_pin_response_is_overwritten_and_confirmed_before_return(self):
        transport = self.module.HAADB('fake', pairing)
        commands = []
        response = None

        def send(command, _deadline):
            nonlocal response
            commands.append(command)
            if command == 'echo CLEARED':
                response = 'CLEARED'
            else:
                marker = re.search(r'HERMES_ADB_[0-9a-f]+', command)[0]
                response = '012345\n' + marker + ':0'

        with (patch.object(transport, 'send', side_effect=send),
              patch.object(transport, 'wait_response',
                           side_effect=lambda pattern, _: pattern.fullmatch(response)) as wait):
            result = transport([*pairing.ADB, 'shell', pairing.PIN_COMMAND], check=True)
        self.assertEqual((result.stdout, commands[-1], response), (b'012345', 'echo CLEARED', 'CLEARED'))
        self.assertEqual(wait.call_count, 2)

    def test_clears_ha_even_if_pin_read_fails(self):
        transport = self.module.HAADB('fake', pairing)
        with (patch.object(transport, 'send') as send,
              patch.object(transport, 'wait_response', side_effect=[TimeoutError, None])):
            with self.assertRaises(RuntimeError):
                transport([*pairing.ADB, 'shell', pairing.PIN_COMMAND])
        self.assertEqual(send.call_args.args[0], 'echo CLEARED')
"""Safety regressions for the Xiaomi pairing harness (offline only).

No SSH, ADB, Home Assistant or network access: the remote RUN is executed
against fake binaries in a temporary directory, and the Python entry point is
driven with injected collaborators.
"""
import contextlib
import io
import os
import subprocess as sp
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

ROOT = Path(__file__).resolve().parent
for name, value in {
    'PI_LAN_HOST': '192.0.2.10',
    'XIAOMI_BLE_PEER': 'AA:BB:CC:DD:EE:01',
    'PI_BLE_ADDR': 'AA:BB:CC:DD:EE:02',
    'PI_SSH_KEY': 'ha-test',
    'ANDROID_ADB_TARGET': '192.0.2.99:5555',
}.items():
    os.environ.setdefault(name, value)

import xiaomi_pair_local as pairing  # noqa: E402
from xiaomi_log_redact import redact_diag_line  # noqa: E402

PEER = 'AA:BB:CC:DD:EE:01'
OTHER = 'AA:BB:CC:DD:EE:99'
FAKE_BT = '''#!/bin/sh
printf '%s\\n' "$*" >> "$FAKE_BT_LOG"
if [ "$1" = pairable ]; then
  [ "$2" = on ] && printf 'yes\\n' > "$FAKE_PAIRABLE_STATE" || printf 'no\\n' > "$FAKE_PAIRABLE_STATE"
  exit 0
fi
if [ "$1" = remove ]; then
  [ "${FAKE_REMOVE_FAILS:-}" = 1 ] && exit 0
  printf '%s\\n' "$2" >> "$FAKE_REMOVED"
  exit 0
fi
if [ "$1" = show ]; then
  printf 'Powered: yes\\nPairable: %s\\nActiveInstances: 0x00 (0)\\n' "$(cat "$FAKE_PAIRABLE_STATE")"
  exit 0
fi
if [ "$1" = devices ] && [ "$2" = Paired ]; then
  while IFS= read -r row; do
    [ -z "$row" ] && continue
    mac=$(printf '%s' "$row" | awk '{print $2}')
    if grep -Fxq "$mac" "$FAKE_REMOVED" 2>/dev/null; then continue; fi
    printf '%s\\n' "$row"
  done <<EOF
$FAKE_PAIRED
EOF
  exit 0
fi
exit 0
'''
FAKE_AGENT = '''#!/bin/sh
printf 'AGENT %s\\n' "$*" >> "$FAKE_BT_LOG"
exit 0
'''


def run_remote_run(paired_rows, peer=PEER, remove_fails=False):
    """Execute pairing.RUN with fake bluetoothctl/agent; return (rc, out, log, removed)."""
    with tempfile.TemporaryDirectory() as td:
        base = Path(td)
        bindir = base / 'bin'
        bindir.mkdir()
        bt = bindir / 'bluetoothctl'
        bt.write_text(FAKE_BT)
        bt.chmod(0o700)
        agent = base / 'hogp'
        agent.write_text(FAKE_AGENT)
        agent.chmod(0o700)
        log = base / 'calls.log'
        removed = base / 'removed'
        removed.touch()
        state = base / 'pairable'
        state.write_text('no\n')
        env = dict(os.environ)
        env.update({
            'PATH': str(bindir) + os.pathsep + env['PATH'],
            'FAKE_BT_LOG': str(log),
            'FAKE_REMOVED': str(removed),
            'FAKE_PAIRABLE_STATE': str(state),
            'FAKE_REMOVE_FAILS': '1' if remove_fails else '0',
            'FAKE_PAIRED': '\n'.join('Device ' + mac + ' ' + label
                                     for mac, label in paired_rows),
            'XIAOMI_BLE_PEER': peer,
        })
        env.pop('XIAOMI_ALLOW_STALE_REMOVE', None)
        if pairing.valid_peer(peer):
            args = ['/bin/sh', '-c', pairing.remote_trial_command(str(agent), peer)]
        else:
            args = ['/bin/sh', '-c', pairing.RUN, 'sh', str(agent)]
        proc = sp.run(args,
                      env=env, capture_output=True, text=True, timeout=25)
        return proc.returncode, proc.stdout, log.read_text(), removed.read_text()


class StaleBondAutoRemovalTests(unittest.TestCase):
    def test_advertisement_flag_reaches_only_pair_mode_when_enabled(self):
        for value, expected in (('', ''), ('1', ' --adv-no-cod')):
            with self.subTest(value=value), patch.dict(os.environ, XIAOMI_ADV_NO_COD=value):
                rc, _, calls, _ = run_remote_run([])
                self.assertEqual(rc, 0)
                self.assertEqual([line for line in calls.splitlines() if line.startswith('AGENT ')],
                                 ['AGENT --check-host', 'AGENT --mode pair' + expected])

    def test_stale_bond_is_removed_automatically_and_verified(self):
        rc, out, calls, removed = run_remote_run([(PEER, 'Pi')])
        self.assertEqual(rc, 0)
        self.assertIn('STALE_PI_BOND_REMOVED', out)
        self.assertEqual(calls.count('remove ' + PEER), 1)
        self.assertEqual(removed.split(), [PEER])

    def test_removal_that_does_not_take_effect_exits_13(self):
        rc, out, calls, removed = run_remote_run([(PEER, 'Pi')], remove_fails=True)
        self.assertEqual(rc, 13)
        self.assertNotIn('STALE_PI_BOND_REMOVED', out)
        self.assertIn('remove ' + PEER, calls)
        self.assertEqual(removed.strip(), '')

    def test_only_the_exact_peer_is_removed_and_the_original_remote_survives(self):
        rc, out, calls, removed = run_remote_run(
            [(PEER, 'Pi'), (OTHER, 'XiaomiMandoOriginal')])
        self.assertEqual(rc, 0)
        self.assertIn('STALE_PI_BOND_REMOVED', out)
        self.assertIn('remove ' + PEER, calls)
        self.assertNotIn('remove ' + OTHER, calls)
        self.assertNotIn(OTHER, removed)
        self.assertEqual(removed.split(), [PEER])

    def test_no_bond_is_left_behind_when_peer_is_absent(self):
        rc, out, calls, removed = run_remote_run([(OTHER, 'XiaomiMandoOriginal')])
        self.assertEqual(rc, 0)
        self.assertNotIn('STALE_PI_BOND_REMOVED', out)
        self.assertNotIn('remove ', calls)
        self.assertEqual(removed.strip(), '')

    def test_crafted_peer_is_rejected_before_any_removal(self):
        rc, out, calls, removed = run_remote_run(
            [(OTHER, 'XiaomiMandoOriginal')], peer=PEER + ' ' + OTHER)
        self.assertEqual(rc, 17)
        self.assertIn('PEER_INVALID', out)
        self.assertNotIn('remove ', calls)
        self.assertNotIn('pairable on', calls)
        self.assertEqual(removed.strip(), '')

    def test_run_has_no_stale_remove_opt_in(self):
        self.assertNotIn('XIAOMI_ALLOW_STALE_REMOVE', pairing.RUN)
        self.assertTrue(pairing.valid_peer(PEER))
        for bad in (PEER + ' ' + OTHER, PEER + ';id', PEER[:-1], PEER + ':01', ''):
            self.assertFalse(pairing.valid_peer(bad), bad)


class BondPrecheckAbortTests(unittest.TestCase):
    NAMES = ('preflight', 'android_bond_precheck', 'run', 'port_open', 'open_assistant')

    def setUp(self):
        self.saved = {name: getattr(pairing, name) for name in self.NAMES}
        self.saved_argv = sys.argv
        sys.argv = ['xiaomi_pair_local.py']

    def tearDown(self):
        for name, value in self.saved.items():
            setattr(pairing, name, value)
        sys.argv = self.saved_argv

    def invoke(self, token):
        calls = []

        def fake_run(args, **kw):
            calls.append('run:' + ' '.join(str(a) for a in args))
            foreground = b'mResumedActivity: ActivityRecord{abcdef u0 com.google.android.leanbacklauncher/.Launcher t1}\n'
            return sp.CompletedProcess(args, 0, foreground, b'')

        pairing.preflight = lambda: calls.append('preflight')
        pairing.android_bond_precheck = lambda: (calls.append('bond_precheck') or token)
        pairing.run = fake_run
        pairing.port_open = lambda: False
        pairing.open_assistant = lambda: calls.append('open_assistant')
        with contextlib.redirect_stdout(io.StringIO()) as out:
            rc = pairing.main()
        return rc, calls, out.getvalue()

    def test_stale_bond_exits_16_with_unpair_message_before_temporary_ssh(self):
        rc, calls, out = self.invoke('STALE')
        self.assertEqual(rc, 16)
        self.assertIn('ANDROID_STALE_BOND_NEEDS_UNPAIR', out)
        self.assertFalse(any('ha os import' in c for c in calls))
        self.assertNotIn('open_assistant', calls)

    def test_bonding_in_progress_exits_16_with_unpair_message(self):
        rc, calls, out = self.invoke('IN_PROGRESS')
        self.assertEqual(rc, 16)
        self.assertIn('ANDROID_STALE_BOND_NEEDS_UNPAIR', out)
        self.assertFalse(any('ha os import' in c for c in calls))
        self.assertNotIn('open_assistant', calls)


class PinHygieneTests(unittest.TestCase):
    def test_screen_pin_keeps_digits_out_of_stdout_and_disk(self):
        saved_run = pairing.run
        with tempfile.TemporaryDirectory() as td:
            previous = os.getcwd()
            os.chdir(td)
            try:
                pairing.run = lambda *a, **kw: sp.CompletedProcess(
                    a, 0, b'654321\n', b'')
                with contextlib.redirect_stdout(io.StringIO()) as out:
                    got = pairing.screen_pin()
                self.assertEqual(got, b'654321')
                self.assertNotIn('654321', out.getvalue())
                self.assertEqual(list(Path(td).iterdir()), [])
            finally:
                os.chdir(previous)
                pairing.run = saved_run


class DiagnosticRedactionTests(unittest.TestCase):
    def test_redacts_both_macs_and_six_digit_codes(self):
        line = 'BondStateMachine ' + PEER + ' pin=123456 other=' + OTHER
        redacted = redact_diag_line(line, PEER)
        self.assertNotIn(PEER, redacted)
        self.assertNotIn(OTHER, redacted)
        self.assertNotIn('123456', redacted)
        self.assertIn('[PI]', redacted)
        self.assertIn('[MAC_REDACTED]', redacted)
        self.assertIn('[PIN_REDACTED]', redacted)

    def test_redacts_long_digit_runs_too(self):
        self.assertEqual(redact_diag_line('passkey 123456789', PEER),
                         'passkey [PIN_REDACTED]')


if __name__ == '__main__':
    unittest.main()

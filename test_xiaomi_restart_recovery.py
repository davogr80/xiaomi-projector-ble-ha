"""Regressions for the Android Bluetooth restart path (offline, device-free).

On this firmware (MiProjLAS2, Android 6.0.1) `service call bluetooth_manager
8` and `... 6` require BLUETOOTH_ADMIN and the shell UID is denied, so the
harness must never attempt the cycle: it reports the blocker and points at the
manual recovery instead.
"""
import contextlib
import io
import os
import unittest
from pathlib import Path
from unittest.mock import patch

from test_xiaomi_pair_safety import pairing


class NoAutomaticRestartTests(unittest.TestCase):
    def test_binder_toggle_helpers_are_removed(self):
        for name in ('restart_android_bluetooth', 'ensure_android_bluetooth_enabled',
                     'wait_bluetooth', 'bluetooth_parcel_bool', 'bluetooth_call',
                     'bluetooth_shell'):
            self.assertFalse(hasattr(pairing, name), name)

    def test_source_never_issues_privileged_binder_calls(self):
        source = Path(pairing.__file__).read_text()
        for needle in ('bluetooth_manager 8', 'bluetooth_manager 6',
                       'bluetooth_manager 5'):
            self.assertNotIn(needle, source)

    def test_in_progress_invokes_no_adb_and_reports_manual_recovery(self):
        calls = []

        def fake_run(*args, **kwargs):
            calls.append(args)
            raise AssertionError('no ADB call is allowed while gating the bond')

        with (patch.object(pairing, 'run', side_effect=fake_run),
              contextlib.redirect_stdout(io.StringIO()) as out):
            status = pairing.gate_bond_state('IN_PROGRESS', True)
        self.assertEqual(status, 16)
        self.assertEqual(calls, [])
        text = out.getvalue()
        self.assertIn('ANDROID_STALE_BOND_NEEDS_UNPAIR token=IN_PROGRESS', text)
        self.assertIn('BT_RESTART_AUTOMATIC_UNAVAILABLE', text)
        self.assertIn('BT_RESTART_MANUAL_REQUIRED', text)
        self.assertNotIn('BT_RESTARTED', text)

    def test_stale_bond_aborts_read_only(self):
        with (patch.object(pairing, 'run') as run,
              contextlib.redirect_stdout(io.StringIO()) as out):
            status = pairing.gate_bond_state('STALE')
        self.assertEqual(status, 16)
        run.assert_not_called()
        self.assertIn('ANDROID_STALE_BOND_NEEDS_UNPAIR token=STALE', out.getvalue())

    def test_readable_state_lets_the_trial_continue(self):
        with (patch.object(pairing, 'run') as run,
              contextlib.redirect_stdout(io.StringIO())):
            self.assertIsNone(pairing.gate_bond_state('NONE'))
            self.assertIsNone(pairing.gate_bond_state('UNKNOWN'))
        run.assert_not_called()

    def test_opt_in_environment_is_reported_as_ignored(self):
        with (patch.dict(os.environ, {'XIAOMI_BT_RESTART': '1'}),
              patch.object(pairing, 'run') as run,
              contextlib.redirect_stdout(io.StringIO()) as out):
            self.assertIsNone(pairing.gate_bond_state('NONE', True))
        run.assert_not_called()
        self.assertIn('BT_RESTART_AUTOMATIC_UNAVAILABLE', out.getvalue())


if __name__ == '__main__':
    unittest.main()

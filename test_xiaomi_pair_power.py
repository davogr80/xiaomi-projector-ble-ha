import unittest
from power_outcome import can_confirm_power_off, classify_attempt


class OutcomeTests(unittest.TestCase):
    def test_nonzero_remote_exit_without_press_is_not_retryable(self):
        self.assertEqual(classify_attempt(['REMOTE_EXIT=2'], 2), 'error')

    def test_partial_press_is_ambiguous(self):
        self.assertEqual(classify_attempt(['POWER_PRESS_ACCEPTED gen=14'], 0), 'ambiguous')

    def test_emit_attempt_without_acceptance_is_still_ambiguous(self):
        self.assertEqual(classify_attempt(['POWER_PRESS_ATTEMPTED', 'POWER_EMIT_ERROR'], 0), 'ambiguous')

    def test_only_explicit_pre_press_abort_can_retry(self):
        self.assertEqual(classify_attempt(['POWER_PROBE_NO_SUBSCRIPTION'], 0), 'retryable')
        self.assertEqual(classify_attempt(['POWER_PROBE_NO_SUBSCRIPTION'], 2), 'error')

    def test_remote_confirmation_marker_is_not_trusted(self):
        self.assertEqual(classify_attempt(['PROJECTOR_OFF_CONFIRMED'], 0), 'ambiguous')

    def test_unknown_success_is_ambiguous(self):
        self.assertEqual(classify_attempt(['POWER_NEW_UNKNOWN_STATUS'], 0), 'ambiguous')

    def test_emitted_marker_alone_is_not_device_confirmation(self):
        self.assertEqual(classify_attempt(['POWER_SIGNAL_EMITTED'], 0), 'ambiguous')

    def test_adb_loss_alone_cannot_confirm_power_off(self):
        self.assertFalse(can_confirm_power_off(False, 10.0))
        self.assertFalse(can_confirm_power_off(True, None))
        self.assertTrue(can_confirm_power_off(True, 10.0))


if __name__ == '__main__':
    unittest.main()


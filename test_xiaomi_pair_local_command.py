import os
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent
for name, value in {
    'PI_LAN_HOST': '192.0.2.10',
    'XIAOMI_BLE_PEER': 'AA:BB:CC:DD:EE:01',
    'PI_BLE_ADDR': 'AA:BB:CC:DD:EE:02',
    'PI_SSH_KEY': 'ha-test',
    'ANDROID_ADB_TARGET': '192.0.2.99:5555',
}.items():
    os.environ.setdefault(name, value)

import xiaomi_pair_local as pairing


class RemoteTrialCommandTests(unittest.TestCase):
    def test_remote_trial_exports_peer_for_host_binary(self):
        builder = getattr(pairing, 'remote_trial_command', None)
        if not callable(builder):
            self.fail('launcher must build a remote command that exports the target peer')
        command = builder('/mnt/data/xiaomi-local-pair.abcdef', 'AA:BB:CC:DD:EE:01')
        self.assertIn('XIAOMI_BLE_PEER=AA:BB:CC:DD:EE:01', command)
        self.assertIn('trial /mnt/data/xiaomi-local-pair.abcdef', command)

    def test_remote_pair_command_checks_host_and_never_uses_power_mode(self):
        self.assertIn('"$p" --check-host', pairing.RUN)
        self.assertIn('timeout -k 2s 165s "$p" --mode pair', pairing.RUN)
        self.assertIn("state=$(bluetoothctl show)", pairing.RUN)
        self.assertIn("Pairable: yes", pairing.RUN)
        self.assertIn("PAIRABLE_ENABLE_FAILED", pairing.RUN)
        self.assertNotIn('--mode pair-power', pairing.RUN)


class AssistantOrderTests(unittest.TestCase):
    def test_assistant_opens_only_after_advert_is_confirmed(self):
        import inspect
        src = inspect.getsource(pairing.main)
        self.assertIn('open_assistant(deadline)', src)
        self.assertLess(src.index('sp.Popen('), src.index('open_assistant(deadline)'),
                        'el asistente no debe abrirse antes de lanzar el anuncio')
        self.assertIn('line == ADVERT_READY', src)
        self.assertEqual(pairing.ADVERT_READY, 'Anuncio y scan response aceptados')
        self.assertNotIn("'ADD_REMOTE'", src.split('sp.Popen(')[0])


if __name__ == '__main__':
    unittest.main()

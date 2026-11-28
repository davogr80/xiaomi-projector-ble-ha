import unittest

from xiaomi_bond_state import bond_verdict, parse_dumpsys_bond

ADDR = 'AA:BB:CC:DD:EE:01'
OTHER = 'AA:BB:CC:DD:EE:99'


class ParseDumpsysBondTests(unittest.TestCase):
    def parse(self, dump):
        return parse_dumpsys_bond(dump.encode(), ADDR)

    def test_state_fields_and_exact_current_address(self):
        self.assertEqual(self.parse(f'Devices:\n  {ADDR.lower()}: Bond state: 11\n'), 11)
        self.assertEqual(self.parse(f'Devices:\n  {OTHER}: bondState=12\n  {ADDR}: bondState=BOND_NONE\n'), 10)

    def test_multiline_bond_state_and_current_bonded_list(self):
        self.assertEqual(self.parse(f'Devices:\n  {ADDR}\n    Bond state: 11\n'), 11)
        self.assertEqual(self.parse(f'Bonded devices:\n  {ADDR} [ LE ] Pi\n'), 12)

    def test_ignores_connection_state_and_historical_events(self):
        history = f'Bond events:\n  {ADDR}: bondState=12\nBondStateMachine: {ADDR} OldState: 10 NewState: 12\n'
        self.assertIsNone(self.parse(history))
        self.assertIsNone(self.parse(f'Devices:\n  {ADDR} connectionState=12\n' + history))
        self.assertEqual(self.parse(f'Devices:\n  {ADDR} bondState=10\n' + history), 10)

    def test_rejects_multiple_addresses_and_conflicting_states(self):
        self.assertIsNone(self.parse(f'Devices:\n  {ADDR} {OTHER} bondState=12\n'))
        self.assertIsNone(self.parse(f'Devices:\n  {ADDR} bondState=10\n  {ADDR} bondState=12\n'))

    def test_truncated_dump_is_unknown(self):
        self.assertIsNone(self.parse(f'Devices:\n  {ADDR} bondState=\n'))

    def test_rejects_non_bytes_and_bad_address(self):
        with self.assertRaises(TypeError):
            parse_dumpsys_bond('text', ADDR)
        with self.assertRaises(ValueError):
            parse_dumpsys_bond(b'x', 'AA:BB')


class BondVerdictTests(unittest.TestCase):
    def test_bonded_blocks_a_new_bond(self):
        token, text = bond_verdict(12)
        self.assertEqual(token, 'STALE')
        self.assertIn('Desempareja', text)

    def test_other_verdicts(self):
        self.assertEqual(bond_verdict(11)[0], 'IN_PROGRESS')
        self.assertEqual(bond_verdict(10)[0], 'NONE')
        self.assertEqual(bond_verdict(None)[0], 'UNKNOWN')

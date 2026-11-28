import os
from pathlib import Path
import subprocess
import tempfile
import unittest

from xiaomi_pin import PIN_COMMAND


def node(text, resource='com.android.tv.settings:id/pairing_key'):
    return f'<node index="0" text="{text}" resource-id="{resource}" />'


class ProjectorPinTests(unittest.TestCase):
    def run_dump(self, *nodes, status=0):
        with tempfile.TemporaryDirectory() as directory:
            base = Path(directory)
            fake = base / 'uiautomator'
            fake.write_text('#!/bin/sh\nprintf "%s" "$TEST_XML" > "$2"\nexit "$TEST_STATUS"\n')
            fake.chmod(0o700)
            command = PIN_COMMAND.replace('/data/local/tmp/', directory + '/')
            result = subprocess.run(
                ['/bin/sh', '-c', command], capture_output=True, timeout=5,
                env={**os.environ, 'PATH': directory + os.pathsep + os.environ['PATH'],
                     'TEST_XML': '<hierarchy>' + ''.join(nodes) + '</hierarchy>',
                     'TEST_STATUS': str(status)})
            self.assertEqual(list(base.iterdir()), [fake])
            self.assertEqual(result.stderr, b'')
            return result

    def test_returns_only_the_dialog_code_with_leading_zero_and_spacing(self):
        result = self.run_dump(node('012 345'), node('987654', 'example:id/status'))
        self.assertEqual((result.returncode, result.stdout), (0, b'012345\n'))

    def test_distinct_dialog_codes_are_ambiguous(self):
        self.assertEqual(self.run_dump(node('012345'), node('999999')).stdout, b'')

    def test_repeated_identical_dialog_codes_are_allowed(self):
        self.assertEqual(self.run_dump(node('012345'), node('012345')).stdout, b'012345\n')

    def test_ignores_invalid_lengths(self):
        self.assertEqual(self.run_dump(node('1234567'), node('12345')).stdout, b'')

    def test_dialog_node_wins_over_other_six_digit_text(self):
        result = self.run_dump(node('123456', 'example:id/status'), node('654321'))
        self.assertEqual(result.stdout, b'654321\n')

    def test_fallback_accepts_single_code_when_firmware_ids_differ(self):
        # Método verificado el 27-11: único texto de seis dígitos en pantalla.
        result = self.run_dump(node('123456', 'example:id/status'), node('Mando', 'example:id/title'))
        self.assertEqual(result.stdout, b'123456\n')

    def test_fallback_rejects_ambiguous_codes(self):
        self.assertEqual(self.run_dump(node('111111', 'example:id/a'),
                                       node('222222', 'example:id/b')).stdout, b'')

    def test_never_uses_projector_sed(self):
        # toybox sed del MiProjLAS2 corrompe la salida y se cuelga con \n.
        self.assertNotIn('sed ', PIN_COMMAND)
        self.assertNotIn('sed\n', PIN_COMMAND)

    def test_real_dump_shape_single_line_with_header(self):
        xml = ("<?xml version='1.0' encoding='UTF-8' standalone='yes' ?><hierarchy rotation=\"0\">"
               '<node index="0" text="" resource-id="" class="android.widget.FrameLayout" content-desc="">'
               '<node index="0" text="Introduce el código" resource-id="x:id/title" class="a" />'
               '<node index="1" text="482 019" resource-id="x:id/code" class="b" /></node></hierarchy>')
        with tempfile.TemporaryDirectory() as directory:
            base = Path(directory)
            fake = base / 'uiautomator'
            fake.write_text('#!/bin/sh\nprintf "%s" "$TEST_XML" > "$2"\n')
            fake.chmod(0o700)
            result = subprocess.run(['/bin/sh', '-c', PIN_COMMAND.replace('/data/local/tmp/', directory + '/')],
                                    capture_output=True, timeout=5,
                                    env={**os.environ, 'PATH': directory + os.pathsep + os.environ['PATH'], 'TEST_XML': xml})
        self.assertEqual(result.stdout, b'482019\n')

    def test_killed_dump_that_wrote_xml_still_returns_code(self):
        # Comportamiento real del MiProjLAS2 (28-11): escribe el XML y sale "Killed".
        result = self.run_dump(node('012345'), status=137)
        self.assertEqual((result.returncode, result.stdout), (0, b'012345\n'))

    def test_dump_that_wrote_nothing_returns_nothing_and_is_removed(self):
        with tempfile.TemporaryDirectory() as directory:
            base = Path(directory)
            fake = base / 'uiautomator'
            fake.write_text('#!/bin/sh\nexit 137\n')
            fake.chmod(0o700)
            result = subprocess.run(['/bin/sh', '-c', PIN_COMMAND.replace('/data/local/tmp/', directory + '/')],
                                    capture_output=True, timeout=5,
                                    env={**os.environ, 'PATH': directory + os.pathsep + os.environ['PATH']})
            self.assertEqual((result.returncode, result.stdout), (1, b''))
            self.assertEqual(list(base.iterdir()), [fake])

"""Pruebas offline del contrato de artefacto; no importan módulos con entorno."""
from pathlib import Path
import hashlib
import tempfile
import unittest

from artifact_check import (AGENT_NAME, ATT_AGENT_NAME, agent_path, artifact_line,
                            build_dir, inspect_artifact, require_artifact)

ROOT = Path(__file__).resolve().parent


def elf_bytes(machine=183, size=64):
    header = b'\x7fELF\x02\x01\x01\x00' + b'\x00' * 8
    header += (2).to_bytes(2, 'little') + machine.to_bytes(2, 'little')
    return header + b'\x00' * (size - len(header))


class PathTests(unittest.TestCase):
    def test_canonical_agent_path_is_build_dir(self):
        self.assertEqual(agent_path('/repo'), Path('/repo/.build/hogp-local-pair'))
        self.assertEqual(build_dir('/repo'), Path('/repo/.build'))
        self.assertEqual(agent_path('/repo', ATT_AGENT_NAME), Path('/repo/.build/hogp-att-host-trial'))


class InspectTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.dir = Path(self.tmp.name)

    def test_missing_artifact_names_the_build_command(self):
        details, problem = inspect_artifact(self.dir / 'nope')
        self.assertIsNone(details)
        self.assertIn('ausente', problem)
        self.assertIn('.build/nope', problem)
        self.assertIn('go build', problem)

    def test_directory_is_not_an_artifact(self):
        (self.dir / 'dir').mkdir()
        details, problem = inspect_artifact(self.dir / 'dir')
        self.assertIsNone(details)
        self.assertIn('no es un fichero regular', problem)

    def test_empty_or_truncated_file_is_rejected(self):
        for name, payload in (('empty', b''), ('short', b'\x7fELF' + b'\x00' * 10)):
            path = self.dir / name
            path.write_bytes(payload)
            details, problem = inspect_artifact(path)
            self.assertIsNone(details, name)
            self.assertIn('vacío o truncado', problem, name)

    def test_text_file_is_rejected(self):
        path = self.dir / 'stale'
        path.write_bytes(b'#!/bin/sh\necho no soy el agente\n' + b'#' * 120)
        details, problem = inspect_artifact(path)
        self.assertIsNone(details)
        self.assertIn('no es un binario ELF Linux', problem)

    def test_valid_elf_reports_size_arch_and_hash(self):
        payload = elf_bytes(size=4096)
        path = self.dir / 'agent'
        path.write_bytes(payload)
        details, problem = inspect_artifact(path)
        self.assertIsNone(problem)
        self.assertEqual(details['size'], len(payload))
        self.assertEqual(details['bits'], 64)
        self.assertEqual(details['machine'], 183)
        self.assertEqual(details['sha256'], hashlib.sha256(payload).hexdigest())
        self.assertTrue(details['path'].endswith('agent'))

    def test_require_raises_runtimeerror_and_passes_through_details(self):
        with self.assertRaises(RuntimeError):
            require_artifact(self.dir / 'missing')
        path = self.dir / 'agent'
        path.write_bytes(elf_bytes())
        self.assertEqual(require_artifact(path)['machine'], 183)

    def test_artifact_line_is_traceable_without_full_hash(self):
        path = self.dir / 'agent'
        path.write_bytes(elf_bytes())
        line = artifact_line(require_artifact(path))
        self.assertTrue(line.startswith('ARTIFACT_OK '))
        self.assertIn('bytes=64', line)
        self.assertIn('sha256=' + hashlib.sha256(path.read_bytes()).hexdigest()[:16], line)


class LauncherContractTests(unittest.TestCase):
    """Regresión del defecto real: BINARY apuntaba fuera de .build y el
    preflight compartido validaba otro nombre, así que podía pasar en falso."""

    def source(self, name):
        return (ROOT / name).read_text(encoding='utf-8')

    def test_launchers_use_canonical_artifact_path(self):
        for name in ('xiaomi_pair_local.py', 'xiaomi_pair_keys.py',
                     'xiaomi_pair_power.py', 'xiaomi_att_host_trial.py'):
            src = self.source(name)
            self.assertIn('agent_path(DIR', src, name)
            self.assertNotIn("DIR / 'pi-pair", src, name)
            self.assertNotIn("DIR / 'hogp", src, name)
            self.assertNotIn("DIR / 'XiaomiPairPrompt'", src, name)

    def test_artifact_is_verified_before_preflight_and_adb(self):
        power = self.source('xiaomi_pair_power.py')
        self.assertLess(power.index('require_artifact(BINARY)'), power.index('lab.preflight(BINARY)'))
        self.assertLess(power.index('lab.preflight(BINARY)'), power.index('if power()'))
        keys = self.source('xiaomi_pair_keys.py')
        self.assertLess(keys.index('require_artifact(BINARY)'), keys.index('lab.preflight(BINARY)'))
        for name in ('xiaomi_pair_local.py', 'xiaomi_att_host_trial.py'):
            src = self.source(name)
            self.assertLess(src.index('require_artifact(BINARY if artifact'),
                            src.index('run([*ADB'), name)

    def test_shared_preflight_no_longer_checks_a_different_binary(self):
        src = self.source('xiaomi_pair_local.py')
        self.assertNotIn("'hogp-local-pair').is_file()", src)
        self.assertNotIn('or False', src)


if __name__ == '__main__':
    unittest.main()

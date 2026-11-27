"""Contrato del artefacto compilado que usan los lanzadores.

Un solo binario (`.build/hogp-local-pair`) contiene todos los modos; el modo se
elige con `--mode`. Este módulo no lee variables de entorno ni toca ADB, SSH o
Bluetooth: solo inspecciona el fichero, para poder probarlo sin dispositivo.
"""
from pathlib import Path
import hashlib

BUILD_DIR_NAME = '.build'
AGENT_NAME = 'hogp-local-pair'
ATT_AGENT_NAME = 'hogp-att-host-trial'
ELF_MAGIC = b'\x7fELF'
ELF_HEADER_MIN = 64


def agent_path(root, name=AGENT_NAME):
    """Ruta canónica del agente bajo `<root>/.build/`."""
    return Path(root) / BUILD_DIR_NAME / name


def build_dir(root):
    """Directorio de artefactos compilados, relativo a la raíz del repo."""
    return Path(root) / BUILD_DIR_NAME


def inspect_artifact(path):
    """Devuelve (detalles, problema). Nunca lanza por un artefacto ausente."""
    p = Path(path)
    if not p.exists():
        return None, (f'artefacto ausente: {p}; compila con '
                      f'`go build -o {BUILD_DIR_NAME}/{p.name} .`')
    if not p.is_file():
        return None, f'el artefacto no es un fichero regular: {p}'
    size = p.stat().st_size
    if size < ELF_HEADER_MIN:
        return None, f'artefacto vacío o truncado: {p} ({size} bytes)'
    with p.open('rb') as fh:
        header = fh.read(20)
    if header[:4] != ELF_MAGIC:
        return None, (f'el artefacto no es un binario ELF Linux: {p} '
                      '(¿build antiguo, fichero de texto o nombre equivocado?)')
    digest = hashlib.sha256()
    with p.open('rb') as fh:
        for chunk in iter(lambda: fh.read(1 << 20), b''):
            digest.update(chunk)
    return {
        'path': str(p.resolve()),
        'size': size,
        'sha256': digest.hexdigest(),
        'bits': 64 if header[4] == 2 else 32,
        'machine': int.from_bytes(header[18:20], 'little'),
    }, None


def require_artifact(path):
    """Exige un artefacto válido y devuelve sus detalles; si no, RuntimeError."""
    details, problem = inspect_artifact(path)
    if problem:
        raise RuntimeError(problem)
    return details


def artifact_line(details):
    """Línea de trazabilidad que imprimen los lanzadores antes de tocar nada."""
    return (f"ARTIFACT_OK path={details['path']} bytes={details['size']} "
            f"bits={details['bits']} machine={details['machine']} "
            f"sha256={details['sha256'][:16]}")

"""Parse current Android Bluetooth device records from dumpsys."""

import re

_MAC = rb'[0-9A-F]{2}(?::[0-9A-F]{2}){5}'
_ADDRESSES = re.compile(rb'(?<![\w:])' + _MAC + rb'(?!\w|:[0-9A-F]{2}(?=[:\s]|$))', re.I)
_DEVICE = re.compile(rb'^(' + _MAC + rb')(?=$|\s|:)', re.I)
_SECTION = re.compile(rb'(?:Bonded devices|Devices):', re.I)
_FIELD = re.compile(
    rb'(?<![\w])bond\s*state\s*[:=]\s*(10|11|12|BOND_NONE|BOND_BONDING|BOND_BONDED)\b', re.I)
_STATES = {b'10': 10, b'11': 11, b'12': 12,
           b'BOND_NONE': 10, b'BOND_BONDING': 11, b'BOND_BONDED': 12}


def parse_dumpsys_bond(text, address):
    """Return the exact peer's unambiguous current state, or None."""
    if not isinstance(text, (bytes, bytearray)):
        raise TypeError('text must be bytes')
    if not isinstance(address, str) or not re.fullmatch(_MAC, address.upper().encode()):
        raise ValueError('address must be a 17-character MAC')
    needle = address.upper().encode()
    section = None
    peer_indent = None
    record_indent = None
    states = set()
    for raw in bytes(text).splitlines():
        line = raw.strip()
        if not line:
            continue
        indent = len(raw) - len(raw.lstrip())
        if _SECTION.fullmatch(line):
            section = indent
            bonded_list = line.lower() == b'bonded devices:'
            peer_indent = record_indent = None
            continue
        if section is None or indent <= section:
            section = peer_indent = None
            continue
        addresses = _ADDRESSES.findall(line)
        device = _DEVICE.match(line)
        if device and (record_indent is None or indent == record_indent):
            record_indent = indent
            peer_indent = None
            if device[1].upper() == needle:
                if len(addresses) != 1:
                    return None
                peer_indent = indent
                if bonded_list:
                    states.add(12)
                line = line[device.end():]
        elif line.endswith(b':') and (record_indent is None or indent <= record_indent):
            section = peer_indent = None
        elif peer_indent is None or indent <= peer_indent or addresses:
            peer_indent = None
        else:
            # Only accept explicit fields on continuation lines.
            if not _FIELD.match(line):
                peer_indent = None
        if peer_indent is not None:
            states.update(_STATES[m[1].upper()] for m in _FIELD.finditer(line))
    return next(iter(states)) if len(states) == 1 else None


def bond_verdict(state):
    if state == 12:
        return 'STALE', ('el proyector aún conserva un vínculo con la Pi (12): '
                         'no creará uno nuevo. Desempareja la Pi en el proyector '
                         'antes de repetir; no basta con borrarlo en BlueZ.')
    if state == 11:
        return 'IN_PROGRESS', ('el proyector está a mitad de un alta (11): '
                               'espera o reinicia su Bluetooth antes de repetir.')
    if state == 10:
        return 'NONE', 'el proyector no tiene vínculo con la Pi (10).'
    return 'UNKNOWN', ('no se pudo leer el estado de vínculo en el proyector; '
                       'el volcado puede estar truncado y no prueba nada.')

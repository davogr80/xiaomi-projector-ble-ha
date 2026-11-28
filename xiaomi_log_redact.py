"""Redaction shared by the pairing harness and its offline diagnostic runner.

Pure functions: no ADB, SSH, network, logging or filesystem access. Android
logs are written to scratch files, so both MACs and six-digit codes must be
removed before anything reaches stdout or disk. The configured peer is replaced
by a neutral marker; every other MAC is fully redacted.
"""
import re

_MAC = re.compile(r'(?i)[0-9a-f]{2}(?::[0-9a-f]{2}){5}')


def redact_diag_line(line, peer_mac):
    """Return `line` with all MACs and any run of six or more digits hidden."""
    text = str(line)
    peer = str(peer_mac).upper()

    def mask(match):
        return '[PI]' if match.group(0).upper() == peer else '[MAC_REDACTED]'

    return re.sub(r'\d{6,}', '[PIN_REDACTED]', _MAC.sub(mask, text))

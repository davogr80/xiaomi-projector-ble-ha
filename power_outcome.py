"""Pure classification of remote Power-probe outcomes; no device dependencies."""

def classify_attempt(lines, exit_code):
    lines = tuple(lines)
    if any(line.startswith(('POWER_PRESS_ACCEPTED', 'POWER_PRESS_ATTEMPTED')) for line in lines):
        return 'ambiguous'
    if any(line.startswith('POWER_SIGNAL_EMITTED') for line in lines):
        return 'ambiguous'
    if 'POWER_PROBE_NO_SUBSCRIPTION' in lines or 'POWER_PROBE_LINK_DOWN' in lines or 'POWER_LINK_DROPPED_BEFORE_SEND' in lines:
        return 'retryable' if exit_code == 0 else 'error'
    if exit_code != 0:
        return 'error'
    return 'ambiguous'


def can_confirm_power_off(disconnect_seen, pressed_at):
    return bool(disconnect_seen and pressed_at is not None)



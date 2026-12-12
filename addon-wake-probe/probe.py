"""One short-lived advertising instance. Never change adapter power or identity."""
import ctypes as c
import json
import os
import struct
import time
import urllib.request

lib = c.CDLL(None, use_errno=True)
fd = lib.socket(31, 3, 1)  # AF_BLUETOOTH/SOCK_RAW/BTPROTO_HCI
addr = struct.pack("<HHH", 31, 65535, 3)  # HCI_CHANNEL_CONTROL
if fd < 0 or lib.bind(fd, addr, len(addr)) < 0:
    raise OSError(c.get_errno(), "MGMT bind")


def command(op, body=b""):
    import select
    os.write(fd, struct.pack("<HHH", op, 0, len(body)) + body)
    end = time.monotonic() + 4
    while select.select([fd], [], [], max(0, end-time.monotonic()))[0]:
        buf = os.read(fd, 65536)
        event, idx, size = struct.unpack_from("<HHH", buf)
        if idx or event not in (1, 2) or size < 3:
            continue
        code, status = struct.unpack_from("<HB", buf, 6)
        if code != op:
            continue
        print(f"op={op:#06x} status={status:#04x}")
        if status or event != 1:
            raise RuntimeError("MGMT rejected command")
        return buf[9:]
    raise TimeoutError("MGMT timeout")


def api(path, data=None):
    req = urllib.request.Request("http://127.0.0.1:8765/"+path, data,
                                 {"Content-Type":"application/json"})
    with urllib.request.urlopen(req, timeout=3) as r:
        return json.load(r)


def instances():
    info = command(0x003d)
    print("capacity", info[6], "active", list(info[8:]))
    if info[6] < 2 or info[4] < 31:
        raise RuntimeError("capacity")
    return list(info[8:])


s = api("state")
print("hogpd", s["version"], "bond", s["bonded"], "link", s["connected"])
instances()
with open("/data/options.json") as f:
    data = bytes.fromhex(json.load(f).get("payload", ""))
if not data:
    print("PREFLIGHT_OK")
    raise SystemExit
if len(data)!=31 or not s["bonded"] or s["connected"] or s.get("commissioning") or not s["monitor_ok"]:
    raise SystemExit("Not in standby or invalid payload")
if not api("quiet", b'{"seconds":24}')["ok"]:
    raise SystemExit("quiet refused")
for _ in range(20):
    time.sleep(.25)
    s=api("state")
    if not s["advertising"] and s["quiet_mgmt_withdrawal"]=="confirmed":
        break
else:
    raise SystemExit("quiet not confirmed")
if instances() or s["connected"] or not s["bonded"]:
    raise SystemExit("busy")
# Legacy Add Advertising, instance 2, no connectable flag, hard timeout 15s.
packet = struct.pack("<BIHHBB", 2, 0, 0, 15, len(data), 0) + data
if command(0x003e, packet) != bytes([2]):
    raise SystemExit("unexpected instance")
try:
    if 2 not in instances():
        raise RuntimeError("not active")
    print("BURST_ON")
    time.sleep(12)
finally:
    if 2 in instances():
        command(0x003f, bytes([2]))
    print("BURST_CLEAN", 2 not in instances())

import hashlib, os, re, pathlib
root=pathlib.Path(__file__).resolve().parent
addr=os.environ['REMOTE_ADDRESS']
if not re.fullmatch(r'(?:[a-fA-F0-9]{2}:){5}[a-fA-F0-9]{2}',addr):raise SystemExit('Invalid REMOTE_ADDRESS')
parts=['0x'+x.lower() for x in addr.split(':')]
(root/'firmware/src/remote_local.h').write_text('static uint8_t remote[]={'+','.join(parts)+'};\n')
s=(root/'beacon.js.in').read_text().replace('@LE_BYTES@',','.join(parts[::-1])).encode()
(root/'beacon_xiaomi_controlado.js').write_bytes(s)
print('FLIPPER_SHA256='+hashlib.sha256(s).hexdigest())

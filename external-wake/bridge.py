import hashlib, json, os, sys, time, socket, pathlib, datetime
import serial, websocket
from serial.tools import list_ports
ROOT=pathlib.Path(__file__).resolve().parent
EVENT='miprojlas2_usb_wake'
JS=b'/ext/apps/Scripts/beacon_xiaomi_controlado.js'
SHA=os.environ['FLIPPER_SHA256']
def log(*a): print(datetime.datetime.now().isoformat(timespec='seconds'),*a,flush=True)
def command(s,msg,marker,timeout):
    s.reset_input_buffer();s.write(msg);s.flush();end=time.monotonic()+timeout;out=b''
    while time.monotonic()<end and len(out)<8192:
        out+=s.read(256)
        if marker in out:return out
    raise TimeoutError('missing serial acknowledgement')
def usb(fire=False):
    backend=(ROOT/'backend').read_text().strip()
    if backend=='flipper':path=os.environ['FLIPPER_PORT']
    elif backend.startswith('xiao:') and backend[5:]:
        path,=[p.device for p in list_ports.comports() if p.vid==0x303a and p.pid==0x1001 and p.serial_number==backend[5:]]
    else: raise ValueError('unknown backend')
    with serial.Serial(path,115200,timeout=.15,write_timeout=2,exclusive=True) as s:
        time.sleep(.65)
        if backend=='flipper':
            raw=command(s,b'storage read '+JS+b'\r',b'RADIO_OFF',4)
            if hashlib.sha256(raw.split(b'Size: 409\r\n')[-1][:409]).hexdigest()!=SHA:raise ValueError('script changed')
            msg=b'js '+JS+b'\r'
        else:
            command(s,b'PING\n',b'XIAO_READY',4);msg=b'WAKE\n'
        log('USB_OK',backend.split(':')[0]);
        if not fire:return
        out=command(s,msg,b'RADIO_OFF',19)
        if not 0<=out.find(b'RADIO_ON')<out.find(b'RADIO_OFF'):raise ValueError('missing start')
        log('RADIO_ON -> RADIO_OFF')
def listen():
    ws=websocket.create_connection(os.environ['HA_WS'],timeout=10,http_no_proxy=['*'])
    try:
        def recv():return json.loads(ws.recv())
        def send(**o):ws.send(json.dumps(o))
        if recv()['type']!='auth_required':raise RuntimeError('handshake')
        send(type='auth',access_token=pathlib.Path(os.environ['HA_TOKEN_FILE']).read_text().strip())
        if recv()['type']!='auth_ok':raise RuntimeError('auth')
        send(id=1,type='subscribe_events',event_type=EVENT)
        if not recv().get('success'):raise RuntimeError('subscribe')
        log('HA_READY');ws.settimeout(35);seq=1
        while True:
            try:r=recv()
            except websocket.WebSocketTimeoutException:
                seq+=1;send(id=seq,type='ping');ws.settimeout(10);r=recv();ws.settimeout(35)
            if r.get('type')!='event' or r.get('id')!=1:continue
            ev=r['event'];op=ev['data'].get('op')
            if ev['event_type']!=EVENT or op not in ('check','wake'):continue
            if abs(time.time()-datetime.datetime.fromisoformat(ev['time_fired']).timestamp())>10: continue
            try:
                if op=='wake':
                    lock=ROOT/'last-wake'
                    if lock.exists() and time.time()-lock.stat().st_mtime<75:log('COOLDOWN');continue
                    with socket.socket() as sock:
                        sock.settimeout(1)
                        if sock.connect_ex((os.environ['PROJECTOR_HOST'],5555))==0:log('ALREADY_ON');continue
                    lock.touch()
                usb(op=='wake')
            except Exception as e:log('USB_ERROR',type(e).__name__)
    finally: ws.close()
if __name__=='__main__':
    if sys.argv[1:]==['check']:usb();sys.exit()
    while True:
        try:listen()
        except Exception as e:log('HA_RETRY',type(e).__name__);time.sleep(8)

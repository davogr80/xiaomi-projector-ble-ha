import pathlib,subprocess,sys,os,time
from serial.tools import list_ports
import serial
root=pathlib.Path(__file__).resolve().parent
os.chdir(root)
def board():
    devices=[p for p in list_ports.comports() if p.vid==0x303a and p.pid==0x1001 and p.serial_number]
    if len(devices)!=1:sys.exit('Conecta una sola XIAO ESP32C3 por USB al Mac; sin cambio de emisor.')
    return devices[0]
if sys.argv[1:]==['flipper']:
    (root/'backend').write_text('flipper\n');sys.exit()
p=board()
print('Puerto',p.device)
if sys.argv[1:]!=['flash-xiao-c3']:sys.exit('Solo consulta. Tras verificar la placa usa flash-xiao-c3.')
subprocess.run([str(root/'.venv/bin/pio'),'run','-t','upload','--upload-port',p.device],cwd='firmware',check=True)
time.sleep(4);q=board()
if q.serial_number!=p.serial_number:sys.exit('Identidad USB distinta. No se cambia emisor.')
with serial.Serial(q.device,115200,timeout=2,exclusive=True) as s:
    time.sleep(2);s.reset_input_buffer();s.write(b'PING\n')
    if s.readline().strip()!=b'XIAO_READY':sys.exit('Sin confirmación, se conserva emisor.')
tmp=root/'backend.tmp';tmp.write_text('xiao:'+q.serial_number+'\n');tmp.replace(root/'backend');print('XIAO preparada. Falta validar encendido físico.')

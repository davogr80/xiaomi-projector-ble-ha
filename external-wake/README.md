# Xiaomi: encendido BLE externo, HOGPD 0.4.13 sin reiniciar BlueZ

HA envía un evento por WebSocket al puente USB. El Flipper anuncia durante 4 s. La Pi conserva el servicio GATT y la suscripción del mando. No ejecutar el antiguo wake exclusivo en la misma radio. Un ciclo con apagado ADB, encendido Flipper y recuperación HOGP cifrada se verificó en el MiProjLAS2. El firmware XIAO ESP32-C3 compila pero aún no se ha probado físicamente. El puente requiere que el Mac esté despierto y la sesión iniciada.

## Instalación en una carpeta independiente, no sobre una instalación activa

1. Python 3.12 y uv: `uv venv --python 3.12 .venv && uv pip install -r requirements.txt`. Copiar `.env.example` a `.env` con permisos 600. Usar solo una red de confianza; preferir wss con certificado válido. No guardar tokens en Git.

| Variable | Contenido |
|---|---|
| HA_WS | URL completa de WebSocket de Home Assistant |
| HA_TOKEN_FILE | Ruta absoluta al archivo privado que contiene únicamente el token |
| PROJECTOR_HOST | Dirección del proyector para comprobar si está despierto |
| FLIPPER_PORT | Puerto serie USB exclusivo del Flipper |
| REMOTE_ADDRESS | Dirección pública del mando propio, orden habitual |
| FLIPPER_SHA256 | Huella impresa por prepare.py |

2. `set -a; source .env; set +a; .venv/bin/python prepare.py`. Actualizar la huella en .env. Instalar el JS generado en `/ext/apps/Scripts/` con un firmware que disponga de blebeacon y CLI js. Cerrar qFlipper. `printf 'flipper\n' > backend`. Ejecutar `bash start.sh check` sin emitir y después `bash start.sh` una sola vez. Para el arranque en macOS, sustituir @DIR@ por el directorio absoluto en launchagent.plist.in y guardar como ~/Library/LaunchAgents/com.david.miproj-usb.plist. Validar con plutil. No duplicar procesos.
3. Los ejemplos HA son extractos, no un paquete instalable. Adaptar entidades, direcciones y servicio antes de fusionar. Usar de scripts-proyector solo `proyector_mando`, `proyector_encender_ble` y `proyector_apagar` en el mando. Las ramas antiguas de alimentación son referencia histórica, no usarlas para cortar corriente; retirar referencias a scripts ausentes. Configurar boot auto en Supervisor. No exponer la API de hogpd fuera de loopback. `miprojlas2_usb_wake` con `op: check` debe registrar USB_OK; `op: wake` requiere reposo real, aplica espera de 75 s y no activa la radio si el puerto ADB responde. RADIO_OFF no demuestra el arranque. Verificar imagen, CCC_RESUMED, READY_FOR_KEYS y eventos DOWN/UP. No se garantiza persistencia de CCC al reiniciar la Pi.
4. XIAO: conectar antena antes de alimentar, comprobar placa y puerto con `.venv/bin/python board.py`. Solo con una XIAO ESP32-C3 identificada, ejecutar `.venv/bin/python board.py flash-xiao-c3`. El cambio se hace tras XIAO_READY. Confirmar tres ciclos reales. Reversión con `.venv/bin/python board.py flipper`, reconectar Flipper y probar check. No sustituir el botón de encendido por la antigua versión que reinicia BlueZ. Mantener el mando físico disponible.

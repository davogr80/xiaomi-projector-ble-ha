# Arnés ADB de laboratorio

Este directorio es **solo para pruebas**. El daemon, la API y cualquier futura
integración de Home Assistant no importan, ejecutan ni dependen de ADB.

- `adb_observe.sh`: lectura de `dumpsys bluetooth_manager` y `logcat`
  (ACL/BOND/HID), con direcciones enmascaradas. No usa `input`, no envía
  teclas, no enciende/apaga el proyector y no borra vínculos.
- `adb_watch_passkey.sh` sigue en directo las líneas candidatas de pairing
  Bluetooth (BLE/HID) en `logcat`, con las mismas máscaras de MAC. Con el
  proyector ya conectado por ADB, ejecuta
  `./tools/lab/adb_watch_passkey.sh <serial-adb-o-host:puerto>` antes del
  intento manual y detén el visor con Ctrl+C. Logcat puede incluir una entrada
  anterior al inicio. El visor solo lee los buffers de log.
- No se usa para el producto: la solución final no puede requerir ADB.
- Nunca se leen ni exportan claves de vínculo ni el fichero de configuración
  Bluetooth de Android.

El PIN de pantalla puede aparecer en el campo `passkey` de
`sspRequestCallback`, pero AOSP lo oculta en compilaciones sin depuración
y el firmware puede registrar mensajes distintos. El visor muestra las
líneas candidatas completas sin interpretar otros números como PIN. Si el
valor aparece, puede quedar en el historial de la terminal.
[Código de BondStateMachine en AOSP](https://android.googlesource.com/platform/packages/apps/Bluetooth/+/master/src/com/android/bluetooth/btservice/BondStateMachine.java)

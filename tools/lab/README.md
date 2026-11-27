# Arnés ADB de laboratorio

Este directorio es **solo para pruebas**. El daemon, la API y cualquier futura
integración de Home Assistant no importan, ejecutan ni dependen de ADB.

- `adb_observe.sh`: lectura de `dumpsys bluetooth_manager` y `logcat`
  (ACL/BOND/HID), con direcciones enmascaradas. No usa `input`, no envía
  teclas, no enciende/apaga el proyector y no borra vínculos.
- No se usa para el producto: la solución final no puede requerir ADB.
- Nunca se leen ni exportan claves de vínculo ni el fichero de configuración
  Bluetooth de Android.

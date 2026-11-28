"""Extract the displayed passkey on Android before returning through ADB.

Only six digits ever leave the projector; the XML dump never does. The parse
runs in awk because the projector's toybox `sed` (Android 6.0.1) is broken:
verified on 2026-11-28 that `echo ab | sed 's/a/x/'` prints `x\\0ab` and a
substitution containing `\\n` never returns. busybox awk on the same build
works and was checked against a sample node on the projector itself.

Selection: a single code in a known passkey-dialog node wins; otherwise the
single six-digit text on screen (the method that worked on 2026-11-27).
Two distinct candidates print nothing.
"""

PIN_COMMAND = r'''umask 077
dump=$(mktemp /data/local/tmp/xiaomi-pair.XXXXXX 2>/dev/null) || dump=/data/local/tmp/xiaomi-pair.$$
: > "$dump" || exit 1
trap 'rm -f -- "$dump"' EXIT
trap 'exit 1' HUP INT TERM
# En el MiProjLAS2 `uiautomator dump` escribe el XML y luego el sistema lo mata
# ("Killed", salida != 0): el código de salida no sirve. El fichero es nuevo y
# está vacío antes del volcado, así que solo vale lo que escribió este volcado.
uiautomator dump "$dump" >/dev/null 2>&1
[ -s "$dump" ] || exit 1
awk '
{ buf = buf $0 }
END {
  n = split(buf, nodes, "<node ")
  for (i = 2; i <= n; i++) {
    s = nodes[i]
    if (!match(s, / text="[0-9 ]+"/)) continue
    t = substr(s, RSTART + 7, RLENGTH - 8)
    gsub(/ /, "", t)
    if (t !~ /^[0-9][0-9][0-9][0-9][0-9][0-9]$/) continue
    if (s ~ /resource-id="(com\.android\.(tv\.)?settings|com\.xiaomi\.mitv\.settings):id\/(pairing_key|pairing_code|pairing_pin|passkey|pin_code)"/) {
      if (!(t in dialog)) { dialog[t] = 1; nd++; pd = t }
    }
    if (!(t in any)) { any[t] = 1; na++; pa = t }
  }
  if (nd == 1) print pd
  else if (nd == 0 && na == 1) print pa
}' "$dump"'''

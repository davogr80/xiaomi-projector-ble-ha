# Xiaomi BLE Wake add-on (HAOS, aarch64)

One-shot Home Assistant add-on for waking the Xiaomi MiProjLAS2 from standby over BLE. It reproduces the original Xiaomi remote's short advertisement from the HAOS host Bluetooth controller; it is not the HOGP key daemon and does not replace the physical remote.

## Verified in the real setup (2026-12-05)

Version 1.0.4 was started once through `script.proyector_encender_ble` while the projector was in standby and its smart plug was on. The log showed HOGPD stop HTTP 200, address spoof, advertising on/off, original HCI address restored, Bluetooth and HOGPD restarted, and exit 0. ADB then confirmed `sys.boot_completed=1`, `mWakefulness=Awake`, and `Display Power: state=ON`. This verifies the actual BLE wake path end to end; it is not merely a successful build.

## Files and rebuild

- `wake.go`: source for the raw HCI advertiser/restorer; the executable is built in the multi-stage image build.
- `run.sh`: one-shot lifecycle, including stopping and restoring the HOGPD add-on and Bluetooth.
- `config.yaml`, `build.yaml`, `Dockerfile`: HAOS add-on metadata, private runtime options and image.

On macOS with Go installed, rebuild a local executable with `./build.sh`. The script cross-compiles for Linux/aarch64 without CGO. The image build compiles the same source; no binary or device-specific address is committed.

## Runtime flow

`script.proyector_encender_ble` starts the manual add-on and waits 30 seconds. The add-on refuses to touch HCI unless Supervisor successfully stops `a8434a44_hogpd`. It then stops BlueZ, lowers `hci0`, emits the advertisement for 12 seconds and runs cleanup on success or failure. Cleanup restores the controller address, brings the adapter up, schedules Bluetooth restart and starts HOGPD again. Supervisor calls use `http://172.30.32.2`; the container uses `with-contenv` so the Supervisor token is available to the process. `host_network` cannot resolve the `supervisor` hostname in this deployment. The controller and peer Bluetooth addresses are read from the add-on's `original_mac` and `remote_mac` options in `/data/options.json`; the public source contains no real device addresses.


## Constraints

- `aarch64` only; host network, host D-Bus and `NET_ADMIN`/`NET_RAW` are required for host-HCI ownership.
- Do not launch repeatedly or while another process owns `hci0`. Use only when the projector is in standby and its power plug is on.
- Configure `original_mac` and `remote_mac` in the Home Assistant add-on options, not in Git. These values identify the host adapter and the Xiaomi remote for this installation.
- The SSH access used during initial deployment was temporary. Its authorized key was removed, but the HAOS `dropbear` listener on port 22222 was still listening at last check; verify/close it through a supported HAOS method before treating that access path as fully closed.

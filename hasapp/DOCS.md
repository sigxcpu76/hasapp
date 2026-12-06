# HASApp — Solar & BMS Drivers

Local Home Assistant App for polling solar inverters and battery BMSs over RS485, RS232, USB-HID, or Modbus TCP and exposing telemetry and controls via Home Assistant MQTT Discovery.

## Supported Drivers

### Inverters
- **Deye / Sunsynk / Sol-Ark** (`deye_1p`, `deye_3p`) — Modbus RTU / TCP (9600 baud, unit 1)
- **Voltronic / Axpert / MPP Solar** (`voltronic_pi30`, `voltronic_pi18`) — RS232/USB-Serial or `/dev/hidraw*` (2400 baud)
- **Voltronic / MPP Solar MPI Hybrid** (`voltronic_pi17`) — Full PI17/SEC over RS232 or Serial-over-TCP (2400 baud), tiered polling, sibling-preserving settings, energy counters, optional `socat_listen` SolarPower passthrough
- **Growatt** (`growatt_sph`) — Modbus RTU / TCP (9600 baud, unit 1)
- **GoodWe** (`goodwe_et`) — Modbus RTU / TCP (9600 baud, unit 247)
- **Sofar Solar** (`sofar_hyd`) — Modbus RTU / TCP (9600 baud, unit 1)

### Battery BMSs & Shunts
- **Victron VE.Direct** (`victron_vedirect`) — SmartShunt, BMV-700/712, and SmartSolar MPPT over VE.Direct serial (19200 8N1) or Serial-over-TCP
- **Pylontech Battery Bank Console** (`pylontech_console`) — RS232 Console CLI or Serial-over-TCP (115200 baud), auto-discovers 1–16 stacked packs, full bank aggregation & RTC clock sync
- **Pylontech RS485** (`pylontech_rs485`) — RS485 YD/T 1363.3 (9600 baud, pack address 2+)
- **Seplos v2** (`seplos_rs485`) — RS485 YD/T 1363.3 (19200 baud, pack address 0+)
- **JK BMS** (`jkbms_rs485`) — RS485 / GPS-UART `4E57` binary (115200 baud)
- **Daly Smart BMS** (`daly_uart`) — UART / RS485 `0xA5` binary (9600 baud, host 64 / `0x40`)

## Setup

1. Install and start the Mosquitto broker app (MQTT credentials are auto-discovered via Home Assistant Supervisor).
2. Start **HASApp** and open **Solar Drivers** in the Home Assistant sidebar (Ingress).
3. Click **+ Add Device**, pick your driver, select your `/dev/serial/by-id/...`, `/dev/hidraw*`, or Modbus TCP `host:port`, and save.
4. Entities appear automatically under **Settings → Devices & services → MQTT**.

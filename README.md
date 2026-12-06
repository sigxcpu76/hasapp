# HASApp — Solar Inverter & Battery BMS Drivers for Home Assistant

[![Add Repository to Home Assistant](https://my.home-assistant.io/badges/supervisor_add_addon_repository.svg)](https://my.home-assistant.io/redirect/supervisor_add_addon_repository/?repository_url=https%3A%2F%2Fgithub.com%2Fsigxcpu76%2Fhasapp)

**HASApp** is a lightweight, pure-Go Home Assistant App (Add-on) that communicates locally with solar inverters, battery BMSs, and shunts over RS485, RS232, USB-HID, or TCP, exposing full real-time telemetry and writable controls via **Home Assistant MQTT Discovery**, an embedded **HA Ingress Web UI**, and a **REST API**.

## Features

- **Single Static Go Binary**: Low memory/CPU footprint, zero Node/Python runtime dependencies.
- **Home Assistant Native**:
  - Automatic MQTT broker discovery via Home Assistant Supervisor (`mqtt:want`).
  - Full MQTT Discovery (`sensor`, `binary_sensor`, `number`, `select`, `switch`, `text`, `button`) including multi-pack `via_device` child devices.
  - Automatic discovery re-publish on Home Assistant restart (`homeassistant/status`).
- **Embedded Ingress Web UI**:
  - Live SSE telemetry dashboard with collapsible diagnostics and on-demand **Poll Now**.
  - Passive USB/sysfs port labeling (`/dev/serial/by-id/*`, `/dev/hidraw*`) + active **Auto-Detect** protocol probing.
  - Model-specific **Configure Settings** forms (SolarPower style) with grouped sections, range validation, dirty-field tracking, safety confirmations, and batch apply.
  - **HA Endpoints** reference modal with exact HA Entity IDs, MQTT topics, and REST `GET`/`PUT` URLs for automations.
- **Shared RS485 Bus Locking**: Safely poll multiple devices sharing an RS485 adapter without wire collisions.

## Supported Hardware (14 Drivers)

### Inverters
| Driver ID | Models | Protocol & Transport |
|---|---|---|
| `deye_1p` | Deye / Sunsynk / Sol-Ark (1-Phase Hybrid) | Modbus RTU (9600) / TCP, unit 1 |
| `deye_3p` | Deye / Sunsynk / Sol-Ark (3-Phase Hybrid) | Modbus RTU (9600) / TCP, unit 1 |
| `voltronic_pi17` | Voltronic / MPP Solar MPI 10kW / InfiniSolar Hybrid | Full PI17/SEC over RS232 (2400) or Serial-over-TCP + `socat` passthrough |
| `voltronic_pi30` | Voltronic / Axpert / PIP-MS/MK/MAX / MPP Solar | PI30 (`QPIGS`/`QPIRI`) over Serial (2400) or `/dev/hidraw*` |
| `voltronic_pi18` | Voltronic / InfiniSolar V / Axpert King & VM III | PI18 (`^P`/`^S`) over Serial (2400) or `/dev/hidraw*` |
| `growatt_sph` | Growatt SPH / SPA / MIN / MOD | Modbus RTU (9600) / TCP, unit 1 |
| `goodwe_et` | GoodWe ET / EH / BT / BH Hybrid | Modbus RTU (9600) / TCP, unit 247 |
| `sofar_hyd` | Sofar HYD-EP / HYD-KTL G3 | Modbus RTU (9600) / TCP, unit 1 |

### Battery BMSs & Shunts
| Driver ID | Models | Protocol & Transport |
|---|---|---|
| `pylontech_console` | Pylontech US2000C / US3000C / US5000 Stack (1–16 packs) | RS232 Console CLI (115200) or Serial-over-TCP, Bank + `via_device` per pack |
| `pylontech_rs485` | Pylontech US2000 / US3000 / US5000 / UP5000 | RS485 YD/T 1363.3 (9600/115200), pack address 2+ |
| `seplos_rs485` | Seplos v2 (10C / 10E / Mason) | RS485 YD/T 1363.3 (19200), pack address 0+ |
| `jkbms_rs485` | JK BMS (B1A / B2A / PB series) | `4E57` binary TLV over RS485/GPS-UART (115200) |
| `daly_uart` | Daly Smart BMS | `0xA5` binary over UART/RS485 (9600) |
| `victron_vedirect` | Victron SmartShunt / BMV-700/712 / SmartSolar MPPT | VE.Direct text protocol (19200) or Serial-over-TCP |

## Installation in Home Assistant

1. Click the **Add Repository** badge above, or manually add `https://github.com/sigxcpu76/hasapp` under **Settings → Apps → App Store → Repositories**.
2. Install **HASApp Solar & BMS Drivers** and start it.
3. Open **Solar Drivers** in the Home Assistant sidebar.
4. Click **Auto-Detect** (or **+ Add Device**) to configure your inverters and batteries.

## Automation Endpoints

- **MQTT State**: `hasapp/<device_id>/state` (JSON)
- **MQTT Command**: `hasapp/<device_id>/set/<entity_id>`
- **MQTT Raw Passthrough**: `hasapp/<device_id>/raw/command` → `hasapp/<device_id>/raw/response`
- **REST API**:
  - `GET /api/devices/{id}` — Full live snapshot
  - `GET /api/devices/{id}/entities/{entity_id}` — Read entity value & metadata
  - `PUT /api/devices/{id}/entities/{entity_id}` — Write `{"value": ...}`
  - `POST /api/devices/{id}/config` — Batch apply `{"changes": {...}}`
  - `POST /api/devices/{id}/poll` — Trigger immediate poll

## Standalone / Local Development

```bash
HASAPP_DATA_DIR=./tmpdata HASAPP_MQTT_HOST=127.0.0.1 go run ./cmd/hasapp
# Open http://localhost:8099
```

## License

MIT — see [LICENSE](LICENSE).

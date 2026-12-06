# Changelog

## 0.1.1

- Added SolarPower-style **MyPower Management** selectors for Voltronic PI17 (`machine_model`, `battery_charging_source`, `load_supply_pv_available`, `load_supply_pv_unavailable`, `ac_output_rated_voltage`, `ac_output_rated_frequency`).
- Published multi-arch GHCR container images (`amd64`, `aarch64`, `armv7`).

## 0.1.0

- Initial production release with 14 solar inverter, battery BMS, and shunt drivers.
- Embedded Home Assistant Ingress web UI with live SSE telemetry, USB/serial port auto-detection, SolarPower-style batch settings configuration, and HA automation endpoints (MQTT Discovery + REST API).
- Full PI17 MPI 10kW protocol support (tiered polling, per-phase R/S/T telemetry, 22 warning binary sensors, sibling-preserving settings, raw command passthrough, optional SolarPower `socat` proxy).
- Full Pylontech RS232 console multi-pack support (aggregated Bank + per-pack `via_device` child devices, per-cell voltages, fault registers, automatic 24h RTC clock sync).

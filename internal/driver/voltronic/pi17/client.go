package pi17

import (
	"bytes"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sigxcpu/hasapp/internal/transport/stream"
)

// ClientOptions configures PI17 serial communication behavior.
type ClientOptions struct {
	Timeout           time.Duration
	Retries           int
	VerifyCRC         bool
	SolarCurrentScale float64 // 0.01 default for MPI 10kW (or 0.1 on some firmwares)
	Logger            *slog.Logger
}

// Client is a thread-safe PI17 protocol client.
type Client struct {
	port              stream.Port
	mu                *sync.Mutex
	timeout           time.Duration
	retries           int
	verifyCRC         bool
	solarCurrentScale float64
	logger            *slog.Logger
}

// NewClient creates a PI17 protocol client sharing portLock (so socat proxy can coordinate).
func NewClient(port stream.Port, portLock *sync.Mutex, opts ClientOptions) *Client {
	if portLock == nil {
		portLock = &sync.Mutex{}
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 3 * time.Second
	}
	if opts.Retries < 0 {
		opts.Retries = 0
	}
	if opts.SolarCurrentScale <= 0 {
		opts.SolarCurrentScale = 0.01
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Client{
		port:              port,
		mu:                portLock,
		timeout:           opts.Timeout,
		retries:           opts.Retries,
		verifyCRC:         opts.VerifyCRC,
		solarCurrentScale: opts.SolarCurrentScale,
		logger:            opts.Logger,
	}
}

// ExchangeRaw sends a fully framed command (with leading ^ and trailing \r) and returns the raw response without \r.
func (c *Client) ExchangeRaw(frame []byte) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	var lastErr error
	attempts := c.retries + 1
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			time.Sleep(100 * time.Millisecond)
		}
		resp, err := c.exchangeOnce(frame)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		c.logger.Debug("pi17 exchange retry", "cmd", strings.TrimSpace(string(frame)), "attempt", attempt+1, "err", err)
		// Reopen port on I/O errors so serial disconnects recover automatically.
		_ = c.port.Close()
	}
	return nil, lastErr
}

func (c *Client) exchangeOnce(frame []byte) ([]byte, error) {
	if err := c.port.Open(); err != nil {
		return nil, err
	}
	_ = c.port.FlushInput()
	_ = c.port.SetWriteTimeout(c.timeout)
	_ = c.port.SetReadTimeout(c.timeout)

	if _, err := c.port.Write(frame); err != nil {
		return nil, fmt.Errorf("write %q: %w", strings.TrimSpace(string(frame)), err)
	}

	deadline := time.Now().Add(c.timeout)
	buf := make([]byte, 0, 512)
	tmp := make([]byte, 256)

	for time.Now().Before(deadline) {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		_ = c.port.SetReadTimeout(remaining)
		n, err := c.port.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			// Discard any garbage bytes before '^'
			if startIdx := bytes.IndexByte(buf, '^'); startIdx > 0 {
				buf = buf[startIdx:]
			}
			if crIdx := bytes.IndexByte(buf, '\r'); crIdx >= 0 {
				return buf[:crIdx], nil
			}
		}
		if err != nil {
			return nil, fmt.Errorf("read response to %q: %w", strings.TrimSpace(string(frame)), err)
		}
	}
	return nil, fmt.Errorf("%w waiting for %q (got %d bytes)", ErrTimeout, strings.TrimSpace(string(frame)), len(buf))
}

// RawCommand accepts a command with or without leading '^' and trailing '\r' and returns the raw response string.
func (c *Client) RawCommand(cmd string) (string, error) {
	cmd = strings.TrimSpace(cmd)
	if !strings.HasPrefix(cmd, "^") {
		cmd = "^" + cmd
	}
	resp, err := c.ExchangeRaw([]byte(cmd + "\r"))
	if err != nil {
		return "", err
	}
	return string(resp), nil
}

func (c *Client) query(body string) (string, error) {
	raw, err := c.ExchangeRaw(BuildQuery(body))
	if err != nil {
		return "", err
	}
	return ParseDataResponse(raw, c.verifyCRC)
}

func (c *Client) queryEnergy(bodyWithoutChecksum string) (string, error) {
	raw, err := c.ExchangeRaw(BuildEnergyQuery(bodyWithoutChecksum))
	if err != nil {
		return "", err
	}
	return ParseDataResponse(raw, c.verifyCRC)
}

func (c *Client) set(body string) error {
	raw, err := c.ExchangeRaw(BuildSet(body))
	if err != nil {
		return err
	}
	return ParseAckResponse(raw, c.verifyCRC)
}

// --- Static / Identity Queries ---

func (c *Client) QueryProtocolID() (string, error) {
	return c.query("PI")
}

func (c *Client) QuerySerialNumber() (string, error) {
	payload, err := c.query("ID")
	if err != nil {
		return "", err
	}
	if len(payload) < 2 {
		return payload, nil
	}
	n, err := strconv.Atoi(payload[:2])
	if err != nil || n <= 0 || 2+n > len(payload) {
		return strings.TrimSpace(payload), nil
	}
	return payload[2 : 2+n], nil
}

func (c *Client) QueryFirmwareVersion() (string, error) {
	payload, err := c.query("VFW")
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(payload, "VERFW:"), nil
}

func (c *Client) QuerySecondaryFirmwareVersion() (string, error) {
	payload, err := c.query("VFW2")
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(payload, "VERFW2:"), nil
}

func (c *Client) QueryDeviceModel() (*DeviceModel, error) {
	payload, err := c.query("MD")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 9 {
		return nil, fmt.Errorf("MD: expected 9 fields, got %d", len(f))
	}
	return &DeviceModel{
		MachineNumber:            f[0],
		RatedVA:                  parseIntDefault(f, 1),
		OutputPowerFactor:        parseIntDefault(f, 2),
		ACInputPhases:            parseIntDefault(f, 3),
		ACOutputPhases:           parseIntDefault(f, 4),
		NominalACOutputVoltage:   parseFloatScaled(f, 5, 0.1),
		NominalACInputVoltage:    parseFloatScaled(f, 6, 0.1),
		BatteryPieceNumber:       parseIntDefault(f, 7),
		BatteryStandardUnitVolts: parseFloatScaled(f, 8, 0.1),
	}, nil
}

func (c *Client) QueryRatedInfo() (*RatedInfo, error) {
	payload, err := c.query("PIRI")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 11 {
		return nil, fmt.Errorf("PIRI: expected 11 fields, got %d", len(f))
	}
	machineType := "unknown"
	switch f[8] {
	case "00":
		machineType = "Grid"
	case "01":
		machineType = "Off-Grid"
	case "10":
		machineType = "Hybrid"
	}
	topology := "Transformerless"
	if f[9] == "1" {
		topology = "Transformer"
	}
	return &RatedInfo{
		ACInputRatedVoltage:   parseFloatScaled(f, 0, 0.1),
		ACInputRatedFrequency: parseFloatScaled(f, 1, 0.1),
		ACInputRatedCurrent:   parseFloatScaled(f, 2, 0.1),
		ACOutputRatedVoltage:  parseFloatScaled(f, 3, 0.1),
		ACOutputRatedCurrent:  parseFloatScaled(f, 4, 0.1),
		MPPTRatedCurrent:      parseFloatScaled(f, 5, 0.1),
		BatteryRatedVoltage:   parseFloatScaled(f, 6, 0.1),
		MPPTTracks:            parseIntDefault(f, 7),
		MachineType:           machineType,
		Topology:              topology,
		ParallelOutputEnabled: parseBool(f, 10),
	}, nil
}

func (c *Client) QueryFirstEnergySavedTime() (string, error) {
	payload, err := c.query("FET")
	if err != nil {
		return "", err
	}
	if len(payload) == 10 {
		return fmt.Sprintf("%s-%s-%s %s:00", payload[0:4], payload[4:6], payload[6:8], payload[8:10]), nil
	}
	return payload, nil
}

func (c *Client) QueryAdjustableRange() (*AdjustableRange, error) {
	payload, err := c.query("MAR")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 24 {
		return nil, fmt.Errorf("MAR: expected 24 fields, got %d", len(f))
	}
	return &AdjustableRange{
		GridHighVoltageMax:      parseFloatScaled(f, 0, 0.1),
		GridHighVoltageMin:      parseFloatScaled(f, 1, 0.1),
		GridLowVoltageMax:       parseFloatScaled(f, 2, 0.1),
		GridLowVoltageMin:       parseFloatScaled(f, 3, 0.1),
		GridHighFreqMax:         parseFloatScaled(f, 4, 0.01),
		GridHighFreqMin:         parseFloatScaled(f, 5, 0.01),
		GridLowFreqMax:          parseFloatScaled(f, 6, 0.01),
		GridLowFreqMin:          parseFloatScaled(f, 7, 0.01),
		FeedWaitTimeMax:         parseIntDefault(f, 8),
		FeedWaitTimeMin:         parseIntDefault(f, 9),
		SolarMaxVoltageMax:      parseFloatScaled(f, 10, 0.1),
		SolarMaxVoltageMin:      parseFloatScaled(f, 11, 0.1),
		SolarMinVoltageMax:      parseFloatScaled(f, 12, 0.1),
		SolarMinVoltageMin:      parseFloatScaled(f, 13, 0.1),
		MPPTMaxVoltageMax:       parseFloatScaled(f, 14, 0.1),
		MPPTMaxVoltageMin:       parseFloatScaled(f, 15, 0.1),
		MPPTMinVoltageMax:       parseFloatScaled(f, 16, 0.1),
		MPPTMinVoltageMin:       parseFloatScaled(f, 17, 0.1),
		BatteryChargeVoltageMax: parseFloatScaled(f, 18, 0.1),
		BatteryChargeVoltageMin: parseFloatScaled(f, 19, 0.1),
		BatteryChargeCurrentMax: parseFloatScaled(f, 20, 0.1),
		BatteryChargeCurrentMin: parseFloatScaled(f, 21, 0.1),
		MaxFeedPowerMax:         parseIntDefault(f, 22),
		MaxFeedPowerMin:         parseIntDefault(f, 23),
	}, nil
}

// --- Telemetry Queries ---

func (c *Client) QueryGeneralStatus() (*GeneralStatus, error) {
	payload, err := c.query("GS")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 24 {
		return nil, fmt.Errorf("GS: expected >=24 fields, got %d", len(f))
	}
	return &GeneralStatus{
		SolarInputVoltage1:         parseFloatScaled(f, 0, 0.1),
		SolarInputVoltage2:         parseFloatScaled(f, 1, 0.1),
		SolarInputCurrent1:         parseFloatScaled(f, 2, c.solarCurrentScale),
		SolarInputCurrent2:         parseFloatScaled(f, 3, c.solarCurrentScale),
		BatteryVoltage:             parseFloatScaled(f, 4, 0.1),
		BatteryCapacity:            parseIntDefault(f, 5),
		BatteryCurrent:             parseFloatScaled(f, 6, 0.1),
		ACInputVoltageR:            parseFloatScaled(f, 7, 0.1),
		ACInputVoltageS:            parseOptFloatScaled(f, 8, 0.1),
		ACInputVoltageT:            parseOptFloatScaled(f, 9, 0.1),
		ACInputFrequency:           parseFloatScaled(f, 10, 0.01),
		ACInputCurrentR:            parseOptFloatScaled(f, 11, 0.1),
		ACInputCurrentS:            parseOptFloatScaled(f, 12, 0.1),
		ACInputCurrentT:            parseOptFloatScaled(f, 13, 0.1),
		ACOutputVoltageR:           parseFloatScaled(f, 14, 0.1),
		ACOutputVoltageS:           parseOptFloatScaled(f, 15, 0.1),
		ACOutputVoltageT:           parseOptFloatScaled(f, 16, 0.1),
		ACOutputFrequency:          parseFloatScaled(f, 17, 0.01),
		ACOutputCurrentR:           parseOptFloatScaled(f, 18, 0.1),
		ACOutputCurrentS:           parseOptFloatScaled(f, 19, 0.1),
		ACOutputCurrentT:           parseOptFloatScaled(f, 20, 0.1),
		InnerTemperature:           parseIntDefault(f, 21),
		ComponentMaxTemperature:    parseIntDefault(f, 22),
		ExternalBatteryTemperature: parseIntDefault(f, 23),
		SettingChangeBit:           parseBool(f, 24),
	}, nil
}

func (c *Client) QueryPowerStatus() (*PowerStatus, error) {
	payload, err := c.query("PS")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 22 {
		return nil, fmt.Errorf("PS: expected 22 fields, got %d", len(f))
	}
	var batPower *int
	if v, ok := parseOptInt(f, 2); ok {
		batPower = &v
	}
	batDir := map[int]string{0: "idle", 1: "charging", 2: "discharging"}[parseIntDefault(f, 19)]
	if batDir == "" {
		batDir = "unknown"
	}
	dcacDir := map[int]string{0: "idle", 1: "ac_to_dc", 2: "dc_to_ac"}[parseIntDefault(f, 20)]
	if dcacDir == "" {
		dcacDir = "unknown"
	}
	lineDir := map[int]string{0: "idle", 1: "input", 2: "output"}[parseIntDefault(f, 21)]
	if lineDir == "" {
		lineDir = "unknown"
	}
	return &PowerStatus{
		SolarInputPower1:         parseIntDefault(f, 0),
		SolarInputPower2:         parseIntDefault(f, 1),
		BatteryPower:             batPower,
		ACInputActivePowerR:      parseIntDefault(f, 3),
		ACInputActivePowerS:      parseIntDefault(f, 4),
		ACInputActivePowerT:      parseIntDefault(f, 5),
		ACInputTotalActivePower:  parseIntDefault(f, 6),
		ACOutputActivePowerR:     parseIntDefault(f, 7),
		ACOutputActivePowerS:     parseIntDefault(f, 8),
		ACOutputActivePowerT:     parseIntDefault(f, 9),
		ACOutputTotalActivePower: parseIntDefault(f, 10),
		ACOutputApparentPowerR:   parseIntDefault(f, 11),
		ACOutputApparentPowerS:   parseIntDefault(f, 12),
		ACOutputApparentPowerT:   parseIntDefault(f, 13),
		ACOutputTotalApparent:    parseIntDefault(f, 14),
		ACOutputPowerPercentage:  parseIntDefault(f, 15),
		ACOutputConnected:        parseBool(f, 16),
		SolarInput1Working:       parseBool(f, 17),
		SolarInput2Working:       parseBool(f, 18),
		BatteryPowerDirection:    batDir,
		DCACPowerDirection:       dcacDir,
		LinePowerDirection:       lineDir,
	}, nil
}

func (c *Client) QueryWorkingMode() (int, string, error) {
	payload, err := c.query("MOD")
	if err != nil {
		return 0, "", err
	}
	code, err := strconv.Atoi(strings.TrimSpace(payload))
	if err != nil {
		return 0, "", fmt.Errorf("MOD: invalid value %q: %w", payload, err)
	}
	name, ok := WorkingModeNames[code]
	if !ok {
		name = fmt.Sprintf("Unknown (%d)", code)
	}
	return code, name, nil
}

func (c *Client) QueryWarningStatus() (*WarningStatus, error) {
	payload, err := c.query("WS")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 22 {
		return nil, fmt.Errorf("WS: expected 22 fields, got %d", len(f))
	}
	return &WarningStatus{
		SolarInput1Loss:           parseBool(f, 0),
		SolarInput2Loss:           parseBool(f, 1),
		SolarInput1VoltageTooHigh: parseBool(f, 2),
		SolarInput2VoltageTooHigh: parseBool(f, 3),
		BatteryUnder:              parseBool(f, 4),
		BatteryLow:                parseBool(f, 5),
		BatteryOpen:               parseBool(f, 6),
		BatteryVoltageTooHigh:     parseBool(f, 7),
		BatteryLowInHybridMode:    parseBool(f, 8),
		GridVoltageHighLoss:       parseBool(f, 9),
		GridVoltageLowLoss:        parseBool(f, 10),
		GridFrequencyHighLoss:     parseBool(f, 11),
		GridFrequencyLowLoss:      parseBool(f, 12),
		ACInputLongTimeAvgOver:    parseBool(f, 13),
		ACInputVoltageLoss:        parseBool(f, 14),
		ACInputFrequencyLoss:      parseBool(f, 15),
		ACInputIsland:             parseBool(f, 16),
		ACInputPhaseDislocation:   parseBool(f, 17),
		OverTemperature:           parseBool(f, 18),
		OverLoad:                  parseBool(f, 19),
		EPOActive:                 parseBool(f, 20),
		ACInputWaveLoss:           parseBool(f, 21),
	}, nil
}

func (c *Client) QueryCurrentFaultStatus() (*FaultStatus, error) {
	payload, err := c.query("CFS")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 2 {
		return nil, fmt.Errorf("CFS: expected 2 fields, got %d", len(f))
	}
	code := parseIntDefault(f, 0)
	return &FaultStatus{
		Code:        code,
		Description: FaultDescription(code),
		StoredID:    parseIntDefault(f, 1),
	}, nil
}

// --- Energy Queries ---

// QueryTotalEnergy returns total generated energy in kWh (^P003ET).
func (c *Client) QueryTotalEnergy() (int, error) {
	payload, err := c.query("ET")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(payload))
}

// QueryYearlyEnergy returns generated energy for the given year in Wh (^P010EYyyyynnn).
func (c *Client) QueryYearlyEnergy(year int) (int, error) {
	payload, err := c.queryEnergy(fmt.Sprintf("EY%04d", year))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(payload))
}

// QueryMonthlyEnergy returns generated energy for year/month in Wh (^P012EMyyyymmnnn).
func (c *Client) QueryMonthlyEnergy(year, month int) (int, error) {
	payload, err := c.queryEnergy(fmt.Sprintf("EM%04d%02d", year, month))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(payload))
}

// QueryDailyEnergy returns generated energy for year/month/day in Wh (^P014EDyyyymmddnnn).
func (c *Client) QueryDailyEnergy(year, month, day int) (int, error) {
	payload, err := c.queryEnergy(fmt.Sprintf("ED%04d%02d%02d", year, month, day))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(payload))
}

// QueryHourlyEnergy returns generated energy for year/month/day/hour in Wh (^P016EHyyyymmddhhnnn).
func (c *Client) QueryHourlyEnergy(year, month, day, hour int) (int, error) {
	payload, err := c.queryEnergy(fmt.Sprintf("EH%04d%02d%02d%02d", year, month, day, hour))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(payload))
}

// --- Settings Queries ---

func (c *Client) QueryFlagStatus() (*FlagStatus, error) {
	payload, err := c.query("FLAG")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 4 {
		return nil, fmt.Errorf("FLAG: expected >=4 fields, got %d", len(f))
	}
	return &FlagStatus{
		MuteBuzzer:                parseBool(f, 0),
		MuteBuzzerInStandby:       parseBool(f, 1),
		MuteBuzzerOnlyOnBatDischg: parseBool(f, 2),
		GeneratorAsACInput:        parseBool(f, 3),
		WideACInputRange:          parseBool(f, 4),
		NGRelayFunction:           parseBool(f, 5),
	}, nil
}

func (c *Client) QueryTime() (string, error) {
	payload, err := c.query("T")
	if err != nil {
		return "", err
	}
	if len(payload) == 14 {
		return fmt.Sprintf("%s-%s-%s %s:%s:%s",
			payload[0:4], payload[4:6], payload[6:8],
			payload[8:10], payload[10:12], payload[12:14]), nil
	}
	return payload, nil
}

func (c *Client) QueryEnergyControlStatus() (*EnergyControlStatus, error) {
	payload, err := c.query("HECS")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 8 {
		return nil, fmt.Errorf("HECS: expected >=8 fields, got %d", len(f))
	}
	prioCode := parseIntDefault(f, 0)
	prioName := SolarPriorityCodeToName[prioCode]
	if prioName == "" {
		prioName = fmt.Sprintf("%02d", prioCode)
	}
	return &EnergyControlStatus{
		SolarEnergyPriority:           prioName,
		SolarChargeBattery:            parseBool(f, 1),
		ACChargeBattery:               parseBool(f, 2),
		FeedPowerToUtility:            parseBool(f, 3),
		BatDischargeToLoadSolarNormal: parseBool(f, 4),
		BatDischargeToLoadSolarLoss:   parseBool(f, 5),
		BatDischargeToGridSolarNormal: parseBool(f, 6),
		BatDischargeToGridSolarLoss:   parseBool(f, 7),
	}, nil
}

func (c *Client) QueryBatterySettings() (*BatterySettings, error) {
	payload, err := c.query("BATS")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 18 {
		return nil, fmt.Errorf("BATS: expected >=18 fields, got %d", len(f))
	}
	btCode := parseIntDefault(f, 10)
	btName := BatteryTypeCodeToName[btCode]
	if btName == "" {
		btName = "Ordinary"
	}
	bs := &BatterySettings{
		MaxChargeCurrent:            parseFloatScaled(f, 0, 0.1),
		ConstantChargeVoltage:       parseFloatScaled(f, 1, 0.1),
		FloatChargeVoltage:          parseFloatScaled(f, 2, 0.1),
		FloatStopChargeCurrent:      parseFloatScaled(f, 3, 0.1),
		FloatKeepChargeTimeMin:      parseIntDefault(f, 4),
		FloatResumeChargeVoltage:    parseFloatScaled(f, 5, 0.1),
		UnderVoltage:                parseFloatScaled(f, 6, 0.1),
		UnderBackVoltage:            parseFloatScaled(f, 7, 0.1),
		WeakVoltageHybrid:           parseFloatScaled(f, 8, 0.1),
		WeakBackVoltageHybrid:       parseFloatScaled(f, 9, 0.1),
		BatteryType:                 btName,
		ACChargerKeepBatteryEnabled: parseBool(f, 13),
		ACChargerKeepBatteryVoltage: parseFloatScaled(f, 14, 0.1),
		TempSensorCompensationMV:    parseFloatScaled(f, 15, 0.1),
		MaxACChargeCurrent:          parseFloatScaled(f, 16, 0.1),
		MaxDischargeCurrentHybrid:   parseIntDefault(f, 17),
	}
	if len(f) >= 21 {
		bs.HasEPS = true
		bs.EPSEnabled = parseBool(f, 18)
		bs.EPSCutoffVoltage = parseFloatScaled(f, 19, 0.1)
		bs.EPSReconnectVoltage = parseFloatScaled(f, 20, 0.1)
	}
	return bs, nil
}

func (c *Client) QueryGridVoltageRange() (*GridVoltageRange, error) {
	payload, err := c.query("GOV")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 4 {
		return nil, fmt.Errorf("GOV: expected 4 fields, got %d", len(f))
	}
	return &GridVoltageRange{
		High:     parseFloatScaled(f, 0, 0.1),
		Low:      parseFloatScaled(f, 1, 0.1),
		HighBack: parseFloatScaled(f, 2, 0.1),
		LowBack:  parseFloatScaled(f, 3, 0.1),
	}, nil
}

func (c *Client) QueryGridFrequencyRange() (*GridFrequencyRange, error) {
	payload, err := c.query("GOF")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 4 {
		return nil, fmt.Errorf("GOF: expected 4 fields, got %d", len(f))
	}
	return &GridFrequencyRange{
		High:     parseFloatScaled(f, 0, 0.01),
		Low:      parseFloatScaled(f, 1, 0.01),
		HighBack: parseFloatScaled(f, 2, 0.01),
		LowBack:  parseFloatScaled(f, 3, 0.01),
	}, nil
}

func (c *Client) QueryMaxOutputPower() (int, error) {
	payload, err := c.query("OPMP")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(payload))
}

func (c *Client) QueryMaxGridFeedPower() (int, error) {
	payload, err := c.query("GPMP")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(payload))
}

func (c *Client) QueryMPPTVoltageRange() (*VoltageRange, error) {
	payload, err := c.query("MPPTV")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 2 {
		return nil, fmt.Errorf("MPPTV: expected 2 fields, got %d", len(f))
	}
	return &VoltageRange{
		High: parseFloatScaled(f, 0, 0.1),
		Low:  parseFloatScaled(f, 1, 0.1),
	}, nil
}

func (c *Client) QuerySolarVoltageRange() (*VoltageRange, error) {
	payload, err := c.query("SV")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 2 {
		return nil, fmt.Errorf("SV: expected 2 fields, got %d", len(f))
	}
	return &VoltageRange{
		High: parseFloatScaled(f, 0, 0.1),
		Low:  parseFloatScaled(f, 1, 0.1),
	}, nil
}

func (c *Client) QueryLCDSleepTime() (int, string, error) {
	payload, err := c.query("LST")
	if err != nil {
		return 0, "", err
	}
	code, err := strconv.Atoi(strings.TrimSpace(payload))
	if err != nil {
		return 0, "", err
	}
	name := LCDSleepCodeToName[code]
	if name == "" {
		name = fmt.Sprintf("%ds", code*30)
	}
	return code, name, nil
}

func (c *Client) QueryMachineModel() (string, string, error) {
	payload, err := c.query("DM")
	if err != nil {
		return "", "", err
	}
	code := strings.TrimSpace(payload)
	return code, MachineModelName(code), nil
}

func (c *Client) QueryGridLongTimeHighVoltage() (float64, error) {
	payload, err := c.query("GLTHV")
	if err != nil {
		return 0, err
	}
	v, err := strconv.Atoi(strings.TrimSpace(payload))
	if err != nil {
		return 0, err
	}
	return float64(v) * 0.1, nil
}

func (c *Client) QueryFeedWaitTime() (int, error) {
	payload, err := c.query("FT")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(payload))
}

func formatHHMM(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) == 4 {
		return raw[0:2] + ":" + raw[2:4]
	}
	return raw
}

func (c *Client) QueryACChargeTimeBucket() (*TimeBucket, error) {
	payload, err := c.query("ACCT")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 2 {
		return nil, fmt.Errorf("ACCT: expected 2 fields, got %d", len(f))
	}
	return &TimeBucket{Start: formatHHMM(f[0]), End: formatHHMM(f[1])}, nil
}

func (c *Client) QueryACLoadTimeBucket() (*TimeBucket, error) {
	payload, err := c.query("ACLT")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 2 {
		return nil, fmt.Errorf("ACLT: expected 2 fields, got %d", len(f))
	}
	return &TimeBucket{Start: formatHHMM(f[0]), End: formatHHMM(f[1])}, nil
}

func parseSignedCal(fields []string, dirIdx, valIdx int) int {
	val := parseIntDefault(fields, valIdx)
	dir := parseIntDefault(fields, dirIdx)
	if dir == 0 {
		return -val
	}
	return val
}

func (c *Client) QueryFeedPowerCalibration() (*FeedPowerCalibration, error) {
	payload, err := c.query("FPADJ")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 8 {
		return nil, fmt.Errorf("FPADJ: expected 8 fields, got %d", len(f))
	}
	return &FeedPowerCalibration{
		Total: parseSignedCal(f, 0, 1),
		R:     parseSignedCal(f, 2, 3),
		S:     parseSignedCal(f, 4, 5),
		T:     parseSignedCal(f, 6, 7),
	}, nil
}

func (c *Client) QueryFeedPowerFactor() (float64, error) {
	payload, err := c.query("FPPF")
	if err != nil {
		return 0, err
	}
	v, err := strconv.Atoi(strings.TrimSpace(payload))
	if err != nil {
		return 0, err
	}
	return DecodePowerFactor(v), nil
}

func (c *Client) QueryAutoAdjustPF() (*AutoAdjustPF, error) {
	payload, err := c.query("AAPF")
	if err != nil {
		return nil, err
	}
	f := SplitFields(payload)
	if len(f) < 3 {
		return nil, fmt.Errorf("AAPF: expected 3 fields, got %d", len(f))
	}
	return &AutoAdjustPF{
		Enabled:      parseBool(f, 0),
		StartPercent: parseIntDefault(f, 1),
		MinPF:        DecodePowerFactor(parseIntDefault(f, 2)),
	}, nil
}

func (c *Client) QueryAllowPhaseLoss() (bool, error) {
	payload, err := c.query("PLE")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(payload) == "1", nil
}

// --- Set Commands (All documented PI17 ^S commands) ---

func boolBit(b bool) int {
	if b {
		return 1
	}
	return 0
}

func round10(v float64) int {
	return int(math.Round(v * 10))
}

func round100(v float64) int {
	return int(math.Round(v * 100))
}

// SetLoadOutputEnable sends ^S005LONn.
func (c *Client) SetLoadOutputEnable(enable bool) error {
	return c.set(fmt.Sprintf("LON%d", boolBit(enable)))
}

// SetFlag sends ^S004Pmn (m=E/D, n=A..F).
func (c *Client) SetFlag(flag byte, enable bool) error {
	mode := byte('D')
	if enable {
		mode = 'E'
	}
	return c.set(fmt.Sprintf("P%c%c", mode, flag))
}

// SetDateTime sends ^S016DATyymmddhhffss.
func (c *Client) SetDateTime(t time.Time) error {
	return c.set("DAT" + t.Format("060102150405"))
}

// SetGridHighVoltage sends ^S009GOHVnnnn (unit 0.1V).
func (c *Client) SetGridHighVoltage(volts float64) error {
	return c.set(fmt.Sprintf("GOHV%04d", round10(volts)))
}

// SetGridLowVoltage sends ^S009GOLVnnnn (unit 0.1V).
func (c *Client) SetGridLowVoltage(volts float64) error {
	return c.set(fmt.Sprintf("GOLV%04d", round10(volts)))
}

// SetGridHighFrequency sends ^S009GOHFnnnn (unit 0.01Hz).
func (c *Client) SetGridHighFrequency(hz float64) error {
	return c.set(fmt.Sprintf("GOHF%04d", round100(hz)))
}

// SetGridLowFrequency sends ^S009GOLFnnnn (unit 0.01Hz).
func (c *Client) SetGridLowFrequency(hz float64) error {
	return c.set(fmt.Sprintf("GOLF%04d", round100(hz)))
}

// SetMaxOutputPower sends ^S011OPMPnnnnnn (unit W).
func (c *Client) SetMaxOutputPower(watts int) error {
	return c.set(fmt.Sprintf("OPMP%06d", watts))
}

// SetMaxGridFeedPower sends ^S011GPMPnnnnnn (unit W).
func (c *Client) SetMaxGridFeedPower(watts int) error {
	return c.set(fmt.Sprintf("GPMP%06d", watts))
}

// SetSolarHighVoltage sends ^S009SIHVnnnn (unit 0.1V).
func (c *Client) SetSolarHighVoltage(volts float64) error {
	return c.set(fmt.Sprintf("SIHV%04d", round10(volts)))
}

// SetSolarLowVoltage sends ^S009SILVnnnn (unit 0.1V).
func (c *Client) SetSolarLowVoltage(volts float64) error {
	return c.set(fmt.Sprintf("SILV%04d", round10(volts)))
}

// SetMPPTHighVoltage sends ^S011MPPTHVnnnn (unit 0.1V).
func (c *Client) SetMPPTHighVoltage(volts float64) error {
	return c.set(fmt.Sprintf("MPPTHV%04d", round10(volts)))
}

// SetMPPTLowVoltage sends ^S011MPPTLVnnnn (unit 0.1V).
func (c *Client) SetMPPTLowVoltage(volts float64) error {
	return c.set(fmt.Sprintf("MPPTLV%04d", round10(volts)))
}

// SetLCDSleepTime sends ^S006LSTnn (00, 01, 02, 10, 20).
func (c *Client) SetLCDSleepTime(code int) error {
	return c.set(fmt.Sprintf("LST%02d", code))
}

// SetMaxChargeCurrent sends ^S010MCHGCnnnn (unit 0.1A).
func (c *Client) SetMaxChargeCurrent(amps float64) error {
	return c.set(fmt.Sprintf("MCHGC%04d", round10(amps)))
}

// SetChargeVoltages sends ^S015MCHGVmmmm,nnnn (CV, Float in 0.1V).
func (c *Client) SetChargeVoltages(cvVolts, floatVolts float64) error {
	return c.set(fmt.Sprintf("MCHGV%04d,%04d", round10(cvVolts), round10(floatVolts)))
}

// SetGridLongTimeHighVoltage sends ^S010GLTHVnnnn (unit 0.1V).
func (c *Client) SetGridLongTimeHighVoltage(volts float64) error {
	return c.set(fmt.Sprintf("GLTHV%04d", round10(volts)))
}

// SetBatteryDischargeVoltages sends ^S025BATDVaaaa,bbbb,cccc,dddd (unit 0.1V).
func (c *Client) SetBatteryDischargeVoltages(under, underBack, weak, weakBack float64) error {
	return c.set(fmt.Sprintf("BATDV%04d,%04d,%04d,%04d",
		round10(under), round10(underBack), round10(weak), round10(weakBack)))
}

// SetSolarEnergyPriority sends ^S006SEPnn (00, 01, 02).
func (c *Client) SetSolarEnergyPriority(code int) error {
	return c.set(fmt.Sprintf("SEP%02d", code))
}

// SetEnergyDistribution sends ^S005EDmn (m=A..G, n=0/1).
func (c *Client) SetEnergyDistribution(key byte, enable bool) error {
	return c.set(fmt.Sprintf("ED%c%d", key, boolBit(enable)))
}

// SetFloatChargerApp sends ^S017BCAaaaa,bbb,cccc (stopCurrent 0.1A, keepMin, resumeV 0.1V).
func (c *Client) SetFloatChargerApp(stopCurrentA float64, keepTimeMin int, resumeVoltageV float64) error {
	return c.set(fmt.Sprintf("BCA%04d,%03d,%04d",
		round10(stopCurrentA), keepTimeMin, round10(resumeVoltageV)))
}

// SetMachineModel sends ^S006DMnnn.
func (c *Client) SetMachineModel(code string) error {
	return c.set(fmt.Sprintf("DM%s", code))
}

// RestoreDefaults sends ^S003PF.
func (c *Client) RestoreDefaults() error {
	return c.set("PF")
}

// SetACOutputFrequency sends ^S004F50 or ^S004F60.
func (c *Client) SetACOutputFrequency(hz int) error {
	if hz != 50 && hz != 60 {
		return fmt.Errorf("invalid AC output frequency %d (must be 50 or 60)", hz)
	}
	return c.set(fmt.Sprintf("F%d", hz))
}

// SetACOutputVoltage sends ^S006Vnnnn (2020, 2080, 2200, 2300, 2400).
func (c *Client) SetACOutputVoltage(volts int) error {
	switch volts {
	case 202, 208, 220, 230, 240:
		return c.set(fmt.Sprintf("V%04d", volts*10))
	default:
		return fmt.Errorf("invalid AC output voltage %d (must be 202, 208, 220, 230, or 240)", volts)
	}
}

// SetFeedWaitTime sends ^S006FTnnn (seconds).
func (c *Client) SetFeedWaitTime(seconds int) error {
	return c.set(fmt.Sprintf("FT%03d", seconds))
}

// SetACChargeTimeBucket sends ^S014ACCTaaaa,bbbb (HHMM,HHMM).
func (c *Client) SetACChargeTimeBucket(startHHMM, endHHMM string) error {
	return c.set(fmt.Sprintf("ACCT%s,%s", startHHMM, endHHMM))
}

// SetACLoadTimeBucket sends ^S014ACLTaaaa,bbbb (HHMM,HHMM).
func (c *Client) SetACLoadTimeBucket(startHHMM, endHHMM string) error {
	return c.set(fmt.Sprintf("ACLT%s,%s", startHHMM, endHHMM))
}

// SetBatteryType sends ^S004BTn (0=Ordinary, 1=Li-Fe).
func (c *Client) SetBatteryType(code int) error {
	return c.set(fmt.Sprintf("BT%d", code))
}

// SetBatteryInstallTime sends ^S016BITyymmddhhffss.
func (c *Client) SetBatteryInstallTime(t time.Time) error {
	return c.set("BIT" + t.Format("060102150405"))
}

// TriggerBatterySelfTest sends ^S004BST (Li-Fe battery charge activation).
func (c *Client) TriggerBatterySelfTest() error {
	return c.set("BST")
}

// SetACChargerKeepBattery sends ^S011ACCBa,bbbb.
func (c *Client) SetACChargerKeepBattery(enable bool, voltageV float64) error {
	return c.set(fmt.Sprintf("ACCB%d,%04d", boolBit(enable), round10(voltageV)))
}

// SetBatteryTempCompensation sends ^S007BTSnnn (unit 0.1mV, range 0..10.0mV).
func (c *Client) SetBatteryTempCompensation(mv float64) error {
	return c.set(fmt.Sprintf("BTS%03d", round10(mv)))
}

// SetMaxACChargeCurrent sends ^S011MUCHGCnnnn (unit 0.1A).
func (c *Client) SetMaxACChargeCurrent(amps float64) error {
	return c.set(fmt.Sprintf("MUCHGC%04d", round10(amps)))
}

// SetFeedPowerCalibration sends ^S012FPADJm,nnnn (phase=="") or ^S013FP<phase>ADJm,nnnn (phase=="R","S","T").
func (c *Client) SetFeedPowerCalibration(phase string, watts int) error {
	dir := 1
	mag := watts
	if watts < 0 {
		dir = 0
		mag = -watts
	}
	if mag > 1000 {
		return fmt.Errorf("calibration power %dW out of range (-1000..+1000)", watts)
	}
	phase = strings.ToUpper(strings.TrimSpace(phase))
	switch phase {
	case "", "TOTAL":
		return c.set(fmt.Sprintf("FPADJ%d,%04d", dir, mag))
	case "R", "S", "T":
		return c.set(fmt.Sprintf("FP%sADJ%d,%04d", phase, dir, mag))
	default:
		return fmt.Errorf("invalid calibration phase %q", phase)
	}
}

// SetBatteryMaxDischargeCurrentHybrid sends ^S009BDCMnnnn (unit 1A, range 10..300).
func (c *Client) SetBatteryMaxDischargeCurrentHybrid(amps int) error {
	return c.set(fmt.Sprintf("BDCM%04d", amps))
}

// SetFeedPowerFactor sends ^S008FPPFnnn.
func (c *Client) SetFeedPowerFactor(pf float64) error {
	code, err := EncodePowerFactor(pf)
	if err != nil {
		return err
	}
	return c.set(fmt.Sprintf("FPPF%03d", code))
}

// SetParallelOutputEnable sends ^S006PALEn.
func (c *Client) SetParallelOutputEnable(enable bool) error {
	return c.set(fmt.Sprintf("PALE%d", boolBit(enable)))
}

// SetAutoAdjustPF sends ^S014AAPFa,bbb,ccc (VDE4105).
func (c *Client) SetAutoAdjustPF(enable bool, startPct int, minPF float64) error {
	pfCode, err := EncodePowerFactor(minPF)
	if err != nil {
		return err
	}
	return c.set(fmt.Sprintf("AAPF%d,%03d,%03d", boolBit(enable), startPct, pfCode))
}

// SetAllowPhaseLoss sends ^S005PLEn.
func (c *Client) SetAllowPhaseLoss(enable bool) error {
	return c.set(fmt.Sprintf("PLE%d", boolBit(enable)))
}

// SetEPS sends ^S015EPSa,bbbb,cccc (5KW model only).
func (c *Client) SetEPS(enable bool, cutoffV, reconnectV float64) error {
	return c.set(fmt.Sprintf("EPS%d,%04d,%04d", boolBit(enable), round10(cutoffV), round10(reconnectV)))
}

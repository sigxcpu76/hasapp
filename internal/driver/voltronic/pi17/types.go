package pi17

import "fmt"

// DeviceModel represents ^P003MD response.
type DeviceModel struct {
	MachineNumber            string
	RatedVA                  int
	OutputPowerFactor        int
	ACInputPhases            int
	ACOutputPhases           int
	NominalACOutputVoltage   float64 // V
	NominalACInputVoltage    float64 // V
	BatteryPieceNumber       int
	BatteryStandardUnitVolts float64 // V
}

// RatedInfo represents ^P005PIRI response.
type RatedInfo struct {
	ACInputRatedVoltage   float64 // V
	ACInputRatedFrequency float64 // Hz
	ACInputRatedCurrent   float64 // A
	ACOutputRatedVoltage  float64 // V
	ACOutputRatedCurrent  float64 // A
	MPPTRatedCurrent      float64 // A
	BatteryRatedVoltage   float64 // V
	MPPTTracks            int
	MachineType           string // grid, off_grid, hybrid
	Topology              string // transformerless, transformer
	ParallelOutputEnabled bool
}

// GeneralStatus represents ^P003GS response.
// Pointer fields may be empty/reserved on some 3-phase inverter firmwares.
type GeneralStatus struct {
	SolarInputVoltage1         float64  // V (0.1V)
	SolarInputVoltage2         float64  // V (0.1V)
	SolarInputCurrent1         float64  // A (scaled by client solarCurrentScale)
	SolarInputCurrent2         float64  // A (scaled by client solarCurrentScale)
	BatteryVoltage             float64  // V (0.1V)
	BatteryCapacity            int      // %
	BatteryCurrent             float64  // A (0.1A, signed: +charge, -discharge)
	ACInputVoltageR            float64  // V (0.1V)
	ACInputVoltageS            *float64 // V
	ACInputVoltageT            *float64 // V
	ACInputFrequency           float64  // Hz (0.01Hz)
	ACInputCurrentR            *float64 // A (0.1A)
	ACInputCurrentS            *float64 // A
	ACInputCurrentT            *float64 // A
	ACOutputVoltageR           float64  // V (0.1V)
	ACOutputVoltageS           *float64 // V
	ACOutputVoltageT           *float64 // V
	ACOutputFrequency          float64  // Hz (0.01Hz)
	ACOutputCurrentR           *float64 // A (0.1A)
	ACOutputCurrentS           *float64 // A
	ACOutputCurrentT           *float64 // A
	InnerTemperature           int      // °C
	ComponentMaxTemperature    int      // °C
	ExternalBatteryTemperature int      // °C
	SettingChangeBit           bool
}

// PowerStatus represents ^P003PS response.
type PowerStatus struct {
	SolarInputPower1         int  // W
	SolarInputPower2         int  // W
	BatteryPower             *int // W (+charge, -discharge; nil if empty on MPI 10kW)
	ACInputActivePowerR      int  // W (+import, -export)
	ACInputActivePowerS      int  // W
	ACInputActivePowerT      int  // W
	ACInputTotalActivePower  int  // W
	ACOutputActivePowerR     int  // W
	ACOutputActivePowerS     int  // W
	ACOutputActivePowerT     int  // W
	ACOutputTotalActivePower int  // W
	ACOutputApparentPowerR   int  // VA
	ACOutputApparentPowerS   int  // VA
	ACOutputApparentPowerT   int  // VA
	ACOutputTotalApparent    int  // VA
	ACOutputPowerPercentage  int  // %
	ACOutputConnected        bool
	SolarInput1Working       bool
	SolarInput2Working       bool
	BatteryPowerDirection    string // idle, charging, discharging
	DCACPowerDirection       string // idle, ac_to_dc, dc_to_ac
	LinePowerDirection       string // idle, input, output
}

// WarningStatus represents ^P003WS response (22 warning flags A..V).
type WarningStatus struct {
	SolarInput1Loss           bool
	SolarInput2Loss           bool
	SolarInput1VoltageTooHigh bool
	SolarInput2VoltageTooHigh bool
	BatteryUnder              bool
	BatteryLow                bool
	BatteryOpen               bool
	BatteryVoltageTooHigh     bool
	BatteryLowInHybridMode    bool
	GridVoltageHighLoss       bool
	GridVoltageLowLoss        bool
	GridFrequencyHighLoss     bool
	GridFrequencyLowLoss      bool
	ACInputLongTimeAvgOver    bool
	ACInputVoltageLoss        bool
	ACInputFrequencyLoss      bool
	ACInputIsland             bool
	ACInputPhaseDislocation   bool
	OverTemperature           bool
	OverLoad                  bool
	EPOActive                 bool
	ACInputWaveLoss           bool
}

// ActiveNames returns a list of currently active warning names.
func (w WarningStatus) ActiveNames() []string {
	type entry struct {
		name string
		on   bool
	}
	all := []entry{
		{"Solar Input 1 Loss", w.SolarInput1Loss},
		{"Solar Input 2 Loss", w.SolarInput2Loss},
		{"Solar Input 1 Voltage Too High", w.SolarInput1VoltageTooHigh},
		{"Solar Input 2 Voltage Too High", w.SolarInput2VoltageTooHigh},
		{"Battery Under Voltage", w.BatteryUnder},
		{"Battery Low", w.BatteryLow},
		{"Battery Disconnected", w.BatteryOpen},
		{"Battery Voltage Too High", w.BatteryVoltageTooHigh},
		{"Battery Low in Hybrid Mode", w.BatteryLowInHybridMode},
		{"Grid Voltage High Loss", w.GridVoltageHighLoss},
		{"Grid Voltage Low Loss", w.GridVoltageLowLoss},
		{"Grid Frequency High Loss", w.GridFrequencyHighLoss},
		{"Grid Frequency Low Loss", w.GridFrequencyLowLoss},
		{"AC Input Long-Time Avg Voltage Over", w.ACInputLongTimeAvgOver},
		{"AC Input Voltage Loss", w.ACInputVoltageLoss},
		{"AC Input Frequency Loss", w.ACInputFrequencyLoss},
		{"AC Input Island", w.ACInputIsland},
		{"AC Input Phase Dislocation", w.ACInputPhaseDislocation},
		{"Over Temperature", w.OverTemperature},
		{"Over Load", w.OverLoad},
		{"EPO Active", w.EPOActive},
		{"AC Input Wave Loss", w.ACInputWaveLoss},
	}
	var active []string
	for _, e := range all {
		if e.on {
			active = append(active, e.name)
		}
	}
	return active
}

// FlagStatus represents ^P005FLAG response (flags A..F).
type FlagStatus struct {
	MuteBuzzer                 bool // A
	MuteBuzzerInStandby        bool // B
	MuteBuzzerOnlyOnBatDischg  bool // C
	GeneratorAsACInput         bool // D
	WideACInputRange           bool // E
	NGRelayFunction            bool // F
}

// EnergyControlStatus represents ^P005HECS response.
type EnergyControlStatus struct {
	SolarEnergyPriority              string // Battery-Load-Grid, Load-Battery-Grid, Load-Grid-Battery
	SolarChargeBattery               bool   // B (EDA)
	ACChargeBattery                  bool   // C (EDB)
	FeedPowerToUtility               bool   // D (EDC)
	BatDischargeToLoadSolarNormal    bool   // E (EDD)
	BatDischargeToLoadSolarLoss      bool   // F (EDE)
	BatDischargeToGridSolarNormal    bool   // G (EDF)
	BatDischargeToGridSolarLoss      bool   // H (EDG)
}

// BatterySettings represents ^P005BATS response.
type BatterySettings struct {
	MaxChargeCurrent                float64 // A (0.1A)
	ConstantChargeVoltage           float64 // V (0.1V)
	FloatChargeVoltage              float64 // V (0.1V)
	FloatStopChargeCurrent          float64 // A (0.1A)
	FloatKeepChargeTimeMin          int     // minutes
	FloatResumeChargeVoltage        float64 // V (0.1V)
	UnderVoltage                    float64 // V (0.1V)
	UnderBackVoltage                float64 // V (0.1V)
	WeakVoltageHybrid               float64 // V (0.1V)
	WeakBackVoltageHybrid           float64 // V (0.1V)
	BatteryType                     string  // Ordinary, Li-Fe
	ACChargerKeepBatteryEnabled     bool
	ACChargerKeepBatteryVoltage     float64 // V (0.1V)
	TempSensorCompensationMV        float64 // mV (0.1mV)
	MaxACChargeCurrent              float64 // A (0.1A)
	MaxDischargeCurrentHybrid       int     // A (1A)
	HasEPS                          bool    // 5KW-only fields present
	EPSEnabled                      bool
	EPSCutoffVoltage                float64 // V (0.1V)
	EPSReconnectVoltage             float64 // V (0.1V)
}

// GridVoltageRange represents ^P004GOV response.
type GridVoltageRange struct {
	High     float64 // V
	Low      float64 // V
	HighBack float64 // V
	LowBack  float64 // V
}

// GridFrequencyRange represents ^P004GOF response.
type GridFrequencyRange struct {
	High     float64 // Hz
	Low      float64 // Hz
	HighBack float64 // Hz
	LowBack  float64 // Hz
}

// VoltageRange represents ^P006MPPTV and ^P003SV responses.
type VoltageRange struct {
	High float64 // V
	Low  float64 // V
}

// FaultStatus represents ^P004CFS response.
type FaultStatus struct {
	Code        int
	Description string
	StoredID    int
}

// TimeBucket represents ^P005ACCT and ^P005ACLT responses.
type TimeBucket struct {
	Start string // "HH:MM"
	End   string // "HH:MM"
}

func (tb TimeBucket) String() string {
	return tb.Start + "-" + tb.End
}

// FeedPowerCalibration represents ^P006FPADJ response (signed watts).
type FeedPowerCalibration struct {
	Total int // W (-1000..+1000)
	R     int // W (-1000..+1000)
	S     int // W (-1000..+1000)
	T     int // W (-1000..+1000)
}

// AutoAdjustPF represents ^P005AAPF response (VDE4105).
type AutoAdjustPF struct {
	Enabled      bool
	StartPercent int     // % (10..90)
	MinPF        float64 // -0.90..-0.99
}

// AdjustableRange represents ^P004MAR response.
type AdjustableRange struct {
	GridHighVoltageMax      float64
	GridHighVoltageMin      float64
	GridLowVoltageMax       float64
	GridLowVoltageMin       float64
	GridHighFreqMax         float64
	GridHighFreqMin         float64
	GridLowFreqMax          float64
	GridLowFreqMin          float64
	FeedWaitTimeMax         int
	FeedWaitTimeMin         int
	SolarMaxVoltageMax      float64
	SolarMaxVoltageMin      float64
	SolarMinVoltageMax      float64
	SolarMinVoltageMin      float64
	MPPTMaxVoltageMax       float64
	MPPTMaxVoltageMin       float64
	MPPTMinVoltageMax       float64
	MPPTMinVoltageMin       float64
	BatteryChargeVoltageMax float64
	BatteryChargeVoltageMin float64
	BatteryChargeCurrentMax float64
	BatteryChargeCurrentMin float64
	MaxFeedPowerMax         int
	MaxFeedPowerMin         int
}

// Lookup tables from Infini-Solar 5KW/10KW PI17 protocol specification.

var WorkingModeNames = map[int]string{
	0: "Power On",
	1: "Standby",
	2: "Bypass",
	3: "Battery",
	4: "Fault",
	5: "Hybrid",
	6: "Charge",
}

var FaultCodeDescriptions = map[int]string{
	0:  "None",
	1:  "BUS voltage exceed upper limit",
	2:  "BUS voltage drop to lower limit",
	3:  "BUS soft start circuit timeout",
	4:  "Inverter voltage soft start timeout",
	5:  "Inverter current exceed upper limit",
	6:  "Over temperature",
	7:  "Inverter relay abnormal",
	8:  "Current sample abnormal when idle",
	9:  "Solar input voltage exceed upper limit",
	10: "SPS power voltage abnormal",
	11: "Solar input current exceed upper limit",
	12: "Leakage current exceed permit range",
	13: "Solar insulation resistance too low",
	14: "Inverter DC current exceed permit range when feeding",
	15: "AC input voltage/frequency mismatch between CPUs",
	16: "Leakage current detect circuit abnormal",
	17: "Communication loss between master and slave CPU",
	18: "Communication data discordant between master and slave CPU",
	19: "AC input ground wire loss",
	22: "Battery voltage exceed upper limit",
	23: "Over load",
	24: "Battery disconnected",
	26: "AC output short",
	27: "Fan lock",
	32: "Battery DC-DC over current",
	33: "AC output voltage too low",
	34: "AC output voltage too high",
	35: "Control board wiring error",
	36: "AC circuit voltage sample error",
}

var SolarPriorityCodeToName = map[int]string{
	0: "Battery-Load-Grid",
	1: "Load-Battery-Grid",
	2: "Load-Grid-Battery",
}

var SolarPriorityNameToCode = map[string]int{
	"Battery-Load-Grid": 0,
	"Load-Battery-Grid": 1,
	"Load-Grid-Battery": 2,
}

var BatteryTypeCodeToName = map[int]string{
	0: "Ordinary",
	1: "Li-Fe",
}

var BatteryTypeNameToCode = map[string]int{
	"Ordinary": 0,
	"Li-Fe":    1,
}

var LCDSleepCodeToName = map[int]string{
	0:  "Always On",
	1:  "30s",
	2:  "60s",
	10: "5m",
	20: "10m",
}

var LCDSleepNameToCode = map[string]int{
	"Always On": 0,
	"30s":       1,
	"60s":       2,
	"5m":        10,
	"10m":       20,
}

var MachineModelCodeToName = map[string]string{
	"050": "050: Hybrid VDE",
	"051": "051: Hybrid AS4777",
	"052": "052: Hybrid DK",
	"053": "053: Hybrid RD1663",
	"054": "054: Hybrid G83",
	"055": "055: Hybrid Taiwan",
	"056": "056: Hybrid USH",
	"057": "057: Hybrid USL",
	"058": "058: Hybrid VDE4105",
	"059": "059: Hybrid Korea",
	"060": "060: Hybrid HongSun",
	"061": "061: Hybrid Sweden",
	"100": "100: Grid VDE",
	"101": "101: Grid AS4777",
	"102": "102: Grid DK",
	"103": "103: Grid RD1663",
	"104": "104: Grid G83",
	"105": "105: Grid Taiwan",
	"106": "106: Grid USH",
	"107": "107: Grid USL",
	"108": "108: Grid VDE4105",
	"109": "109: Grid Korea",
	"110": "110: Grid HongSun",
	"111": "111: Grid Sweden",
	"150": "150: Off Grid",
	"151": "151: Off Grid 3",
}

func FaultDescription(code int) string {
	if desc, ok := FaultCodeDescriptions[code]; ok {
		return desc
	}
	return fmt.Sprintf("Unknown fault %02d", code)
}

func MachineModelName(code string) string {
	if name, ok := MachineModelCodeToName[code]; ok {
		return name
	}
	return code
}

// DecodePowerFactor converts PI17 nnn (090..100 => +0.90..+1.00, 190..199 => -0.90..-0.99) to float64.
func DecodePowerFactor(raw int) float64 {
	if raw >= 190 && raw <= 199 {
		return -float64(raw-100) / 100.0
	}
	return float64(raw) / 100.0
}

// EncodePowerFactor converts float64 (-0.99..-0.90 or +0.90..+1.00) to PI17 nnn.
func EncodePowerFactor(pf float64) (int, error) {
	if pf >= 0.90 && pf <= 1.005 {
		v := int(pf*100 + 0.5)
		if v < 90 {
			v = 90
		}
		if v > 100 {
			v = 100
		}
		return v, nil
	}
	if pf <= -0.90 && pf >= -0.995 {
		v := int((-pf)*100 + 0.5)
		if v < 90 {
			v = 90
		}
		if v > 99 {
			v = 99
		}
		return 100 + v, nil
	}
	return 0, fmt.Errorf("power factor %.2f out of valid range (-0.99..-0.90 or 0.90..1.00)", pf)
}

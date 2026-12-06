package console

import "time"

// PowerSummary holds one battery row from the `pwr` command.
type PowerSummary struct {
	ID             int
	VoltageV       float64
	CurrentA       float64
	TemperatureC   float64
	TempLowC       float64
	TempHighC      float64
	CellVoltLowV   float64
	CellVoltHighV  float64
	BaseStatus     string
	VoltStatus     string
	CurrStatus     string
	TempStatus     string
	SOC            float64
	Time           string
	CellVoltStatus string
	CellTempStatus string
	MosfetTempC    float64
	MosfetStatus   string
	HasMosfetTemp  bool
}

// PowerDetail holds detailed fields from `pwr <n>`.
type PowerDetail struct {
	ID            int
	VoltageV      float64
	CurrentA      float64
	TemperatureC  float64
	SOC           float64
	TotalAh       float64
	MaxVoltageV   float64
	ChargeTimes   int64
	BasicStatus   string
	VoltStatus    string
	CurrStatus    string
	TempStatus    string
	CoulStatus    string
	SOHStatus     string
	HeaterStatus  string
	BatEvents     string
	PowerEvents   string
	SystemFault   string
	HasDetail     bool
}

// CellInfo holds one cell row from `bat <n>`.
type CellInfo struct {
	Index        int     // 0-based index from BMS (0..14)
	VoltageV     float64 // volts
	CurrentA     float64 // amps
	TemperatureC float64 // celsius
	BaseStatus   string
	VoltStatus   string
	CurrStatus   string
	TempStatus   string
	SOC          float64 // percent
	CoulombAh    float64 // remaining Ah
	Balancing    bool    // BAL == Y
}

// DeviceInfo holds metadata from `info [n]`.
type DeviceInfo struct {
	Address       int
	Manufacturer  string
	DeviceName    string
	BoardVersion  string
	Board         string
	MainSoftVer   string
	SoftVer       string
	BootVer       string
	CommVer       string
	ReleaseDate   string
	Barcode       string
	Specification string
	CellNumber    int
	MaxDischgA    float64
	MaxChargeA    float64
}

// BatteryStats holds lifetime counters and SOH from `stat <n>`.
type BatteryStats struct {
	Address        int
	SOH            float64
	CycleTimes     int64
	ChargeTimes    int64
	IdleTimes      int64
	ShutTimes      int64
	ResetTimes     int64
	PwrPercent     float64
	PwrCoulomb     int64
	DischargeCapAh float64
	COCTimes       int64
	COC2Times      int64
	DOCTimes       int64
	DOC2Times      int64
	SCTimes        int64
	BatOVTimes     int64
	BatHVTimes     int64
	BatLVTimes     int64
	BatUVTimes     int64
	PwrOVTimes     int64
	PwrHVTimes     int64
	PwrLVTimes     int64
	PwrUVTimes     int64
	SOHTimes       int64
	BMICERRTimes   int64
	LifeWarnTimes  int64
	LifeAlarmTimes int64
	HasStats       bool
}

// BatterySnapshot merges all known data for a single physical battery module.
type BatterySnapshot struct {
	ID      int
	Summary PowerSummary
	Detail  PowerDetail
	Cells   []CellInfo
	Info    DeviceInfo
	Stats   BatteryStats

	// Derived metrics.
	PowerW          float64
	ChargePowerW    float64
	DischargePowerW float64
	CellDeltaMV     float64
	TotalAh         float64
	RemainingAh     float64
	TotalKWh        float64
	RemainingKWh    float64
	BalancingCells  int
	AnyBalancing    bool
	MinCellID       int // 1-based cell number (1..15)
	MaxCellID       int // 1-based cell number (1..15)
	HeaterOn        bool
	HasAlarm        bool
}

// BankSnapshot is the aggregated overall view across all present batteries.
type BankSnapshot struct {
	Timestamp       time.Time
	BatteryCount    int
	VoltageV        float64
	CurrentA        float64
	AverageCurrentA float64
	PowerW          float64
	ChargePowerW    float64
	DischargePowerW float64
	SOC             float64
	RemainingAh     float64
	TotalAh         float64
	RemainingKWh    float64
	TotalKWh        float64
	TemperatureC    float64
	TempLowC        float64
	TempHighC       float64
	MosfetTempC     float64
	HasMosfetTemp   bool
	CellVoltLowV    float64
	CellVoltHighV   float64
	CellDeltaMV     float64
	SOH             float64
	SOHMin          float64
	HasSOH          bool
	CycleCount      float64
	CycleCountMax   int64
	HasCycles       bool
	BalancingCells  int
	AnyBalancing    bool
	HeaterOn        bool
	HasAlarm        bool
	BaseStatus      string
	VoltStatus      string
	CurrStatus      string
	TempStatus      string
	CellVoltStatus  string
	CellTempStatus  string
	MosfetStatus    string
	SOHStatus       string
	RTCTime         string
}

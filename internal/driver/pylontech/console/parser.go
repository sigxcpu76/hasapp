package console

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// ParsePwr parses the multi-battery table returned by the `pwr` command.
func ParsePwr(raw string) ([]PowerSummary, error) {
	var out []PowerSummary
	for _, line := range splitLines(raw) {
		fields := strings.Fields(line)
		if len(fields) < 13 {
			continue
		}
		id, err := strconv.Atoi(fields[0])
		if err != nil || id <= 0 || id > 16 {
			continue
		}
		if fields[1] == "-" || strings.EqualFold(fields[8], "Absent") {
			continue
		}

		s := PowerSummary{
			ID:            id,
			VoltageV:      parseMilli(fields[1]),
			CurrentA:      parseMilli(fields[2]),
			TemperatureC:  parseMilli(fields[3]),
			TempLowC:      parseMilli(fields[4]),
			TempHighC:     parseMilli(fields[5]),
			CellVoltLowV:  parseMilli(fields[6]),
			CellVoltHighV: parseMilli(fields[7]),
			BaseStatus:    fields[8],
			VoltStatus:    fields[9],
			CurrStatus:    fields[10],
			TempStatus:    fields[11],
			SOC:           parsePercent(fields[12]),
		}

		// Time is usually two tokens: YYYY-MM-DD HH:MM:SS.
		idx := 13
		if len(fields) > idx && fields[idx] != "-" {
			if len(fields) > idx+1 && strings.Contains(fields[idx+1], ":") {
				s.Time = fields[idx] + " " + fields[idx+1]
				idx += 2
			} else {
				s.Time = fields[idx]
				idx++
			}
		} else if len(fields) > idx {
			idx++
		}

		if len(fields) > idx && fields[idx] != "-" {
			s.CellVoltStatus = fields[idx]
		}
		idx++
		if len(fields) > idx && fields[idx] != "-" {
			s.CellTempStatus = fields[idx]
		}
		idx++
		if len(fields) > idx && fields[idx] != "-" {
			if v, err := strconv.ParseFloat(fields[idx], 64); err == nil {
				s.MosfetTempC = v / 1000.0
				s.HasMosfetTemp = true
			}
		}
		idx++
		if len(fields) > idx && fields[idx] != "-" {
			s.MosfetStatus = fields[idx]
		}

		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no batteries found in pwr output")
	}
	return out, nil
}

// ParsePwrDetail parses the key-value block returned by `pwr <n>`.
func ParsePwrDetail(id int, raw string) (PowerDetail, error) {
	d := PowerDetail{ID: id}
	found := false

	for _, line := range splitLines(raw) {
		k, v, ok := splitKV(line)
		if !ok {
			continue
		}
		found = true
		switch normalizeKey(k) {
		case "voltage":
			d.VoltageV = parseFirstFloat(v) / 1000.0
		case "current":
			d.CurrentA = parseFirstFloat(v) / 1000.0
		case "temperature":
			d.TemperatureC = parseFirstFloat(v) / 1000.0
		case "coulomb":
			d.SOC = parseFirstFloat(v)
		case "total coulomb":
			d.TotalAh = parseFirstFloat(v) / 1000.0
		case "max voltage":
			d.MaxVoltageV = parseFirstFloat(v) / 1000.0
		case "charge times":
			d.ChargeTimes = parseFirstInt(v)
		case "basic status":
			d.BasicStatus = firstToken(v)
		case "volt status":
			d.VoltStatus = firstToken(v)
		case "current status":
			d.CurrStatus = firstToken(v)
		case "tmpr. status", "temp status", "temperature status":
			d.TempStatus = firstToken(v)
		case "coul. status", "coulomb status":
			d.CoulStatus = firstToken(v)
		case "soh. status", "soh status":
			d.SOHStatus = firstToken(v)
		case "heater status":
			d.HeaterStatus = firstToken(v)
		case "bat events":
			d.BatEvents = firstToken(v)
		case "power events":
			d.PowerEvents = firstToken(v)
		case "system fault":
			d.SystemFault = firstToken(v)
		}
	}

	if !found {
		return d, fmt.Errorf("no key-value fields found in pwr %d output", id)
	}
	d.HasDetail = true
	return d, nil
}

// ParseBat parses per-cell rows returned by `bat <n>`.
func ParseBat(raw string) ([]CellInfo, error) {
	var cells []CellInfo
	for _, line := range splitLines(raw) {
		fields := strings.Fields(line)
		if len(fields) < 11 {
			continue
		}
		idx, err := strconv.Atoi(fields[0])
		if err != nil || idx < 0 || idx > 32 {
			continue
		}
		voltMV, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			continue
		}

		c := CellInfo{
			Index:        idx,
			VoltageV:     voltMV / 1000.0,
			CurrentA:     parseMilli(fields[2]),
			TemperatureC: parseMilli(fields[3]),
			BaseStatus:   fields[4],
			VoltStatus:   fields[5],
			CurrStatus:   fields[6],
			TempStatus:   fields[7],
			SOC:          parsePercent(fields[8]),
			CoulombAh:    parseMilli(fields[9]),
		}

		balIdx := 10
		if strings.EqualFold(fields[10], "mAH") && len(fields) > 11 {
			balIdx = 11
		}
		if len(fields) > balIdx {
			c.Balancing = strings.EqualFold(fields[balIdx], "Y")
		}
		cells = append(cells, c)
	}
	if len(cells) == 0 {
		return nil, fmt.Errorf("no cells found in bat output")
	}
	return cells, nil
}

// ParseInfo parses device metadata returned by `info [n]`.
func ParseInfo(raw string) (DeviceInfo, error) {
	var info DeviceInfo
	found := false

	for _, line := range splitLines(raw) {
		k, v, ok := splitKV(line)
		if !ok {
			continue
		}
		found = true
		switch normalizeKey(k) {
		case "device address":
			info.Address = int(parseFirstInt(v))
		case "manufacturer":
			info.Manufacturer = v
		case "device name":
			info.DeviceName = v
		case "board version":
			info.BoardVersion = v
		case "board":
			info.Board = v
		case "main soft version":
			info.MainSoftVer = v
		case "soft version":
			info.SoftVer = v
		case "boot version":
			info.BootVer = v
		case "comm version":
			info.CommVer = v
		case "release date":
			info.ReleaseDate = v
		case "barcode":
			info.Barcode = v
		case "specification":
			info.Specification = v
		case "cell number":
			info.CellNumber = int(parseFirstInt(v))
		case "max dischg curr":
			info.MaxDischgA = parseMilliSuffix(v)
		case "max charge curr":
			info.MaxChargeA = parseMilliSuffix(v)
		}
	}

	if !found {
		return info, fmt.Errorf("no fields found in info output")
	}
	return info, nil
}

// ParseStat parses lifetime statistics returned by `stat <n>`.
func ParseStat(id int, raw string) (BatteryStats, error) {
	st := BatteryStats{Address: id}
	found := false

	for _, line := range splitLines(raw) {
		k, v, ok := splitKV(line)
		if !ok {
			continue
		}
		found = true
		switch normalizeKey(k) {
		case "soh":
			st.SOH = parseFirstFloat(v)
		case "cycle times":
			st.CycleTimes = parseFirstInt(v)
		case "charge times":
			st.ChargeTimes = parseFirstInt(v)
		case "idle times":
			st.IdleTimes = parseFirstInt(v)
		case "shut times":
			st.ShutTimes = parseFirstInt(v)
		case "reset times":
			st.ResetTimes = parseFirstInt(v)
		case "pwr percent":
			st.PwrPercent = parseFirstFloat(v)
		case "pwr coulomb":
			st.PwrCoulomb = parseFirstInt(v)
		case "dsg cap":
			// Dsg Cap is reported in mAh.
			st.DischargeCapAh = parseFirstFloat(v) / 1000.0
		case "coc times":
			st.COCTimes = parseFirstInt(v)
		case "coc2 times":
			st.COC2Times = parseFirstInt(v)
		case "doc times":
			st.DOCTimes = parseFirstInt(v)
		case "doc2 times":
			st.DOC2Times = parseFirstInt(v)
		case "sc times":
			st.SCTimes = parseFirstInt(v)
		case "bat ov times":
			st.BatOVTimes = parseFirstInt(v)
		case "bat hv times":
			st.BatHVTimes = parseFirstInt(v)
		case "bat lv times":
			st.BatLVTimes = parseFirstInt(v)
		case "bat uv times":
			st.BatUVTimes = parseFirstInt(v)
		case "pwr ov times":
			st.PwrOVTimes = parseFirstInt(v)
		case "pwr hv times":
			st.PwrHVTimes = parseFirstInt(v)
		case "pwr lv times":
			st.PwrLVTimes = parseFirstInt(v)
		case "pwr uv times":
			st.PwrUVTimes = parseFirstInt(v)
		case "soh times":
			st.SOHTimes = parseFirstInt(v)
		case "bmicerr times":
			st.BMICERRTimes = parseFirstInt(v)
		case "lifewarn times":
			st.LifeWarnTimes = parseFirstInt(v)
		case "lifealarm times":
			st.LifeAlarmTimes = parseFirstInt(v)
		}
	}

	if !found {
		return st, fmt.Errorf("no fields found in stat %d output", id)
	}
	st.HasStats = true
	return st, nil
}

// ComputeDerived updates derived fields on a BatterySnapshot.
func (b *BatterySnapshot) ComputeDerived() {
	b.PowerW = roundTo(b.Summary.VoltageV*b.Summary.CurrentA, 2)
	if b.PowerW > 0 {
		b.ChargePowerW = b.PowerW
		b.DischargePowerW = 0
	} else {
		b.ChargePowerW = 0
		b.DischargePowerW = roundTo(-b.PowerW, 2)
	}

	b.CellDeltaMV = roundTo((b.Summary.CellVoltHighV-b.Summary.CellVoltLowV)*1000.0, 1)

	// Determine TotalAh from pwr <n> detail, or fallback to specification (e.g. "48V/50AH").
	b.TotalAh = b.Detail.TotalAh
	if b.TotalAh <= 0 {
		b.TotalAh = parseSpecAh(b.Info.Specification)
	}

	// RemainingAh: prefer average cell coulomb if cells are available, else TotalAh * SOC%.
	if len(b.Cells) > 0 {
		var sumAh float64
		minV := math.MaxFloat64
		maxV := -math.MaxFloat64
		b.BalancingCells = 0
		for _, c := range b.Cells {
			sumAh += c.CoulombAh
			if c.Balancing {
				b.BalancingCells++
			}
			if c.VoltageV < minV {
				minV = c.VoltageV
				b.MinCellID = c.Index + 1
			}
			if c.VoltageV > maxV {
				maxV = c.VoltageV
				b.MaxCellID = c.Index + 1
			}
		}
		b.RemainingAh = roundTo(sumAh/float64(len(b.Cells)), 2)
		b.AnyBalancing = b.BalancingCells > 0
	} else if b.TotalAh > 0 {
		b.RemainingAh = roundTo(b.TotalAh*b.Summary.SOC/100.0, 2)
	}

	nominalV := 48.0
	if b.Summary.VoltageV > 0 {
		b.RemainingKWh = roundTo(b.RemainingAh*b.Summary.VoltageV/1000.0, 3)
	}
	if b.TotalAh > 0 {
		b.TotalKWh = roundTo(b.TotalAh*nominalV/1000.0, 3)
	}

	b.HeaterOn = strings.EqualFold(b.Detail.HeaterStatus, "ON")
	b.HasAlarm = b.computeAlarm()
}

func (b *BatterySnapshot) computeAlarm() bool {
	statuses := []string{
		b.Summary.VoltStatus,
		b.Summary.CurrStatus,
		b.Summary.TempStatus,
		b.Summary.CellVoltStatus,
		b.Summary.CellTempStatus,
		b.Summary.MosfetStatus,
		b.Detail.CoulStatus,
		b.Detail.SOHStatus,
	}
	for _, st := range statuses {
		if st != "" && !strings.EqualFold(st, "Normal") {
			return true
		}
	}
	for _, hexField := range []string{b.Detail.BatEvents, b.Detail.PowerEvents, b.Detail.SystemFault} {
		if hexField != "" && hexField != "0x0" && hexField != "0" {
			return true
		}
	}
	return false
}

// AggregateBank computes the overall BankSnapshot from all present batteries.
func AggregateBank(batteries []*BatterySnapshot, now time.Time) BankSnapshot {
	bank := BankSnapshot{
		Timestamp:    now,
		BatteryCount: len(batteries),
	}
	if len(batteries) == 0 {
		bank.BaseStatus = "Offline"
		return bank
	}

	n := float64(len(batteries))
	minTemp := math.MaxFloat64
	maxTemp := -math.MaxFloat64
	minCellV := math.MaxFloat64
	maxCellV := -math.MaxFloat64
	maxMosfet := -math.MaxFloat64

	var weightedSOCNum, weightedSOCDen float64
	var sohSum float64
	sohMin := math.MaxFloat64
	var sohCount int
	var cycleSum float64
	var cycleCount int

	baseCounts := make(map[string]int)

	for _, b := range batteries {
		bank.VoltageV += b.Summary.VoltageV
		bank.CurrentA += b.Summary.CurrentA
		bank.PowerW += b.PowerW
		bank.TemperatureC += b.Summary.TemperatureC

		if b.Summary.TempLowC < minTemp {
			minTemp = b.Summary.TempLowC
		}
		if b.Summary.TempHighC > maxTemp {
			maxTemp = b.Summary.TempHighC
		}
		if b.Summary.CellVoltLowV > 0 && b.Summary.CellVoltLowV < minCellV {
			minCellV = b.Summary.CellVoltLowV
		}
		if b.Summary.CellVoltHighV > maxCellV {
			maxCellV = b.Summary.CellVoltHighV
		}
		if b.Summary.HasMosfetTemp {
			bank.HasMosfetTemp = true
			if b.Summary.MosfetTempC > maxMosfet {
				maxMosfet = b.Summary.MosfetTempC
			}
		}

		weight := b.TotalAh
		if weight <= 0 {
			weight = 1.0
		}
		weightedSOCNum += b.Summary.SOC * weight
		weightedSOCDen += weight

		bank.RemainingAh += b.RemainingAh
		bank.TotalAh += b.TotalAh
		bank.RemainingKWh += b.RemainingKWh
		bank.TotalKWh += b.TotalKWh

		bank.BalancingCells += b.BalancingCells
		if b.AnyBalancing {
			bank.AnyBalancing = true
		}
		if b.HeaterOn {
			bank.HeaterOn = true
		}
		if b.HasAlarm {
			bank.HasAlarm = true
		}

		if b.Stats.HasStats {
			if b.Stats.SOH > 0 {
				sohSum += b.Stats.SOH
				if b.Stats.SOH < sohMin {
					sohMin = b.Stats.SOH
				}
				sohCount++
			}
			cycleSum += float64(b.Stats.CycleTimes)
			if b.Stats.CycleTimes > bank.CycleCountMax {
				bank.CycleCountMax = b.Stats.CycleTimes
			}
			cycleCount++
		}

		if b.Summary.BaseStatus != "" {
			baseCounts[b.Summary.BaseStatus]++
		}
		if bank.RTCTime == "" && b.Summary.Time != "" {
			bank.RTCTime = b.Summary.Time
		}

		bank.VoltStatus = mergeStatus(bank.VoltStatus, b.Summary.VoltStatus)
		bank.CurrStatus = mergeStatus(bank.CurrStatus, b.Summary.CurrStatus)
		bank.TempStatus = mergeStatus(bank.TempStatus, b.Summary.TempStatus)
		bank.CellVoltStatus = mergeStatus(bank.CellVoltStatus, b.Summary.CellVoltStatus)
		bank.CellTempStatus = mergeStatus(bank.CellTempStatus, b.Summary.CellTempStatus)
		bank.MosfetStatus = mergeStatus(bank.MosfetStatus, b.Summary.MosfetStatus)
		bank.SOHStatus = mergeStatus(bank.SOHStatus, b.Detail.SOHStatus)
	}

	bank.VoltageV = roundTo(bank.VoltageV/n, 3)
	bank.CurrentA = roundTo(bank.CurrentA, 3)
	bank.AverageCurrentA = roundTo(bank.CurrentA/n, 3)
	bank.PowerW = roundTo(bank.PowerW, 2)
	if bank.PowerW > 0 {
		bank.ChargePowerW = bank.PowerW
	} else {
		bank.DischargePowerW = roundTo(-bank.PowerW, 2)
	}

	bank.TemperatureC = roundTo(bank.TemperatureC/n, 2)
	if minTemp != math.MaxFloat64 {
		bank.TempLowC = roundTo(minTemp, 2)
	}
	if maxTemp != -math.MaxFloat64 {
		bank.TempHighC = roundTo(maxTemp, 2)
	}
	if bank.HasMosfetTemp {
		bank.MosfetTempC = roundTo(maxMosfet, 2)
	}
	if minCellV != math.MaxFloat64 {
		bank.CellVoltLowV = roundTo(minCellV, 3)
	}
	if maxCellV != -math.MaxFloat64 {
		bank.CellVoltHighV = roundTo(maxCellV, 3)
	}
	if bank.CellVoltHighV > 0 && bank.CellVoltLowV > 0 {
		bank.CellDeltaMV = roundTo((bank.CellVoltHighV-bank.CellVoltLowV)*1000.0, 1)
	}

	if weightedSOCDen > 0 {
		bank.SOC = roundTo(weightedSOCNum/weightedSOCDen, 1)
	}
	bank.RemainingAh = roundTo(bank.RemainingAh, 2)
	bank.TotalAh = roundTo(bank.TotalAh, 2)
	bank.RemainingKWh = roundTo(bank.RemainingKWh, 3)
	bank.TotalKWh = roundTo(bank.TotalKWh, 3)

	if sohCount > 0 {
		bank.HasSOH = true
		bank.SOH = roundTo(sohSum/float64(sohCount), 1)
		bank.SOHMin = roundTo(sohMin, 1)
	}
	if cycleCount > 0 {
		bank.HasCycles = true
		bank.CycleCount = roundTo(cycleSum/float64(cycleCount), 1)
	}

	bank.BaseStatus = deriveBankBaseStatus(baseCounts, bank.CurrentA)
	return bank
}

func deriveBankBaseStatus(counts map[string]int, totalCurrentA float64) string {
	if len(counts) == 1 {
		for k := range counts {
			return k
		}
	}
	if totalCurrentA > 0.1 {
		return "Charge"
	}
	if totalCurrentA < -0.1 {
		return "Dischg"
	}
	if counts["Charge"] > 0 && counts["Dischg"] == 0 {
		return "Charge"
	}
	if counts["Dischg"] > 0 && counts["Charge"] == 0 {
		return "Dischg"
	}
	if counts["Idle"] > 0 && len(counts) == 1 {
		return "Idle"
	}
	if len(counts) > 1 {
		return "Mixed"
	}
	return "Idle"
}

func mergeStatus(current, next string) string {
	if next == "" {
		return current
	}
	if current == "" || strings.EqualFold(current, "Normal") {
		return next
	}
	return current
}

func splitLines(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	return strings.Split(raw, "\n")
}

func splitKV(line string) (string, string, bool) {
	idx := strings.Index(line, ":")
	if idx < 0 {
		return "", "", false
	}
	k := strings.TrimSpace(line[:idx])
	v := strings.TrimSpace(line[idx+1:])
	if k == "" {
		return "", "", false
	}
	return k, v, true
}

func normalizeKey(k string) string {
	return strings.ToLower(strings.Join(strings.Fields(k), " "))
}

func firstToken(v string) string {
	fields := strings.Fields(v)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func parseFirstFloat(v string) float64 {
	tok := firstToken(v)
	tok = strings.TrimSuffix(tok, "%")
	f, _ := strconv.ParseFloat(tok, 64)
	return f
}

func parseFirstInt(v string) int64 {
	tok := firstToken(v)
	n, _ := strconv.ParseInt(tok, 10, 64)
	return n
}

func parseMilli(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return f / 1000.0
}

func parseMilliSuffix(v string) float64 {
	tok := strings.TrimSuffix(strings.TrimSuffix(firstToken(v), "mA"), "ma")
	f, err := strconv.ParseFloat(tok, 64)
	if err != nil {
		return 0
	}
	return f / 1000.0
}

func parsePercent(s string) float64 {
	s = strings.TrimSuffix(s, "%")
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return f
}

func parseSpecAh(spec string) float64 {
	// Example: "48V/50AH"
	parts := strings.Split(strings.ToUpper(spec), "/")
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if strings.HasSuffix(p, "AH") {
			v, err := strconv.ParseFloat(strings.TrimSuffix(p, "AH"), 64)
			if err == nil {
				return v
			}
		}
	}
	return 0
}

func roundTo(v float64, decimals int) float64 {
	pow := math.Pow(10, float64(decimals))
	return math.Round(v*pow) / pow
}

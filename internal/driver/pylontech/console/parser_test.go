package console

import (
	"math"
	"testing"
	"time"
)

const samplePwr = `pylon>pwr
@
Power Volt   Curr   Tempr  Tlow   Thigh  Vlow   Vhigh  Base.St  Volt.St  Curr.St  Temp.St  Coulomb  Time                 B.V.St   B.T.St   MosTempr M.T.St  
1     49838  0      15800  12800  13300  3322   3323   Idle     Normal   Normal   Normal   99%      2026-11-30 00:28:37  Normal   Normal  14000    Normal  
2     49836  -1500  14700  12200  12300  3322   3323   Dischg   Normal   Normal   Normal   94%      2026-11-30 00:28:34  Normal   Normal  13300    Normal  
3     50416  0      14300  11300  12000  3264   3369   Dischg   Normal   DOC2     Normal   96%      2026-11-30 00:28:35  Normal   Normal  12500    Normal  
4     49843  500    13800  10800  11200  3322   3323   Charge   Normal   Normal   Normal   91%      2026-11-30 00:28:33  Normal   Normal  12200    Normal  
5     -      -      -      -      -      -      -      Absent   -        -        -        -        -                    -        -       
Command completed successfully
`

const samplePwrDetail = `pylon>pwr 1
@
 ----------------------------
 Power  1

 Voltage         : 49838       mV
 Current         : 0           mA
 Temperature     : 15800       mC
 Coulomb         : 99          %
 Total Coulomb   : 50000       mAH
 Max Voltage     : 54000       mV
 Charge Times    : 47027       
 Basic Status    : Idle    
 Volt Status     : Normal  
 Current Status  : Normal  
 Tmpr. Status    : Normal  
 Coul. Status    : Normal  
 Soh. Status     : Normal  
 Heater Status   : OFF     
 Protect ENA     : BOV BHV BLV
 Bat Events      : 0x0        
 Power Events    : 0x0        
 System Fault    : 0x0        
 ----------------------------
Command completed successfully
`

const sampleBat = `pylon>bat 1
@
Battery  Volt     Curr     Tempr    Base State   Volt. State  Curr. State  Temp. State  SOC          Coulomb      BAL         
0        3323     0        13300    Idle         Normal       Normal       Normal       100%         47684 mAH      N
1        3323     0        13300    Idle         Normal       Normal       Normal       99%         47474 mAH      Y
2        3322     0        13300    Idle         Normal       Normal       Normal       100%         47681 mAH      N
3        3320     0        12800    Idle         Normal       Normal       Normal       100%         47685 mAH      N
Command completed successfully
`

const sampleInfo = `info
@
Device address      : 1
Manufacturer        : Pylon
Device name         : US2000C
Board version       : V10R04
Board               : NF4.E2
Main Soft version   : B69.13.0.0
Soft  version       : V1.4
Boot  version       : V1.0
Comm version        : V2.0
Release Date        : 22-01-24
Barcode             : H223021C32233531

Specification       : 48V/50AH
Cell Number         : 15
Max Dischg Curr     : -90000mA
Max Charge Curr     : 90000mA
Command completed successfully
`

const sampleStat = `pylon>stat 1
@
Device address           1
Charge Times    :    47027
Idle Times      :    46765
DOC2 Times      :        0
SC Times        :        8
Bat OV Times    :     1941
Bat UV Times    :        0
Shut Times      :       38
Reset Times     :       68
SOH Times       :     1165
CYCLE Times     :      428
SOH             :       96
Pwr Percent     :       99
Pwr Coulomb     : 170907768
Dsg Cap         : 21420799
Command completed successfully
`

func almostEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestParsePwr(t *testing.T) {
	rows, err := ParsePwr(samplePwr)
	if err != nil {
		t.Fatalf("ParsePwr failed: %v", err)
	}
	if len(rows) != 4 {
		t.Fatalf("expected 4 present batteries, got %d", len(rows))
	}
	if !almostEqual(rows[0].VoltageV, 49.838, 0.001) {
		t.Errorf("bat 1 voltage = %v, want 49.838", rows[0].VoltageV)
	}
	if !almostEqual(rows[1].CurrentA, -1.5, 0.001) {
		t.Errorf("bat 2 current = %v, want -1.5", rows[1].CurrentA)
	}
	if rows[0].Time != "2026-11-30 00:28:37" {
		t.Errorf("bat 1 time = %q", rows[0].Time)
	}
	if !rows[0].HasMosfetTemp || !almostEqual(rows[0].MosfetTempC, 14.0, 0.01) {
		t.Errorf("bat 1 mosfet temp = %v (has=%v)", rows[0].MosfetTempC, rows[0].HasMosfetTemp)
	}
	if rows[2].CurrStatus != "DOC2" {
		t.Errorf("bat 3 curr status = %q, want DOC2", rows[2].CurrStatus)
	}
}

func TestParsePwrDetailBatInfoStat(t *testing.T) {
	detail, err := ParsePwrDetail(1, samplePwrDetail)
	if err != nil {
		t.Fatalf("ParsePwrDetail: %v", err)
	}
	if !almostEqual(detail.TotalAh, 50.0, 0.01) || detail.HeaterStatus != "OFF" || detail.SystemFault != "0x0" {
		t.Errorf("unexpected detail: %+v", detail)
	}

	cells, err := ParseBat(sampleBat)
	if err != nil {
		t.Fatalf("ParseBat: %v", err)
	}
	if len(cells) != 4 {
		t.Fatalf("expected 4 cells, got %d", len(cells))
	}
	if !cells[1].Balancing || cells[0].Balancing {
		t.Errorf("unexpected balancing flags: c0=%v c1=%v", cells[0].Balancing, cells[1].Balancing)
	}
	if !almostEqual(cells[0].CoulombAh, 47.684, 0.001) {
		t.Errorf("cell 0 coulomb = %v, want 47.684", cells[0].CoulombAh)
	}

	info, err := ParseInfo(sampleInfo)
	if err != nil {
		t.Fatalf("ParseInfo: %v", err)
	}
	if info.DeviceName != "US2000C" || info.Barcode != "H223021C32233531" || info.CellNumber != 15 {
		t.Errorf("unexpected info: %+v", info)
	}

	st, err := ParseStat(1, sampleStat)
	if err != nil {
		t.Fatalf("ParseStat: %v", err)
	}
	if st.SOH != 96 || st.CycleTimes != 428 || !almostEqual(st.DischargeCapAh, 21420.799, 0.01) {
		t.Errorf("unexpected stats: %+v", st)
	}
}

func TestAggregateBank(t *testing.T) {
	rows, err := ParsePwr(samplePwr)
	if err != nil {
		t.Fatalf("ParsePwr: %v", err)
	}
	detail, _ := ParsePwrDetail(1, samplePwrDetail)
	cells, _ := ParseBat(sampleBat)
	st, _ := ParseStat(1, sampleStat)

	var snaps []*BatterySnapshot
	for _, r := range rows {
		snap := &BatterySnapshot{
			ID:      r.ID,
			Summary: r,
			Detail:  detail,
			Stats:   st,
		}
		if r.ID == 1 {
			snap.Cells = cells
		}
		snap.ComputeDerived()
		snaps = append(snaps, snap)
	}

	bank := AggregateBank(snaps, time.Now())
	if bank.BatteryCount != 4 {
		t.Fatalf("bank count = %d, want 4", bank.BatteryCount)
	}
	// Current sum: 0 + (-1.5) + 0 + 0.5 = -1.0 A
	if !almostEqual(bank.CurrentA, -1.0, 0.001) {
		t.Errorf("bank current = %v, want -1.0", bank.CurrentA)
	}
	// Min temp low across stack is 10.8 C (bat 4), max temp high is 13.3 C (bat 1)
	if !almostEqual(bank.TempLowC, 10.8, 0.01) || !almostEqual(bank.TempHighC, 13.3, 0.01) {
		t.Errorf("bank temp bounds = [%v, %v], want [10.8, 13.3]", bank.TempLowC, bank.TempHighC)
	}
	// Min cell V is 3.264 V (bat 3), max cell V is 3.369 V (bat 3), delta = 105 mV
	if !almostEqual(bank.CellVoltLowV, 3.264, 0.001) || !almostEqual(bank.CellVoltHighV, 3.369, 0.001) || !almostEqual(bank.CellDeltaMV, 105.0, 0.1) {
		t.Errorf("bank cell voltages = [%v, %v] delta=%v", bank.CellVoltLowV, bank.CellVoltHighV, bank.CellDeltaMV)
	}
	// SOC avg across 4 equal 50Ah batteries: (99+94+96+91)/4 = 95.0%
	if !almostEqual(bank.SOC, 95.0, 0.1) {
		t.Errorf("bank SOC = %v, want 95.0", bank.SOC)
	}
	// Bat 3 has DOC2 -> alarm must be true and bank CurrStatus == DOC2
	if !bank.HasAlarm || bank.CurrStatus != "DOC2" {
		t.Errorf("expected bank alarm with DOC2, got alarm=%v curr_status=%q", bank.HasAlarm, bank.CurrStatus)
	}
	if !bank.AnyBalancing || bank.BalancingCells != 1 {
		t.Errorf("expected 1 balancing cell, got any=%v count=%d", bank.AnyBalancing, bank.BalancingCells)
	}
}

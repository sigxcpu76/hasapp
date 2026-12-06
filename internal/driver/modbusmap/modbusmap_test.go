package modbusmap

import (
	"context"
	"testing"

	"github.com/sigxcpu/hasapp/internal/model"
)

type memModbus struct {
	holding map[uint16]uint16
	reads   int
	writes  map[uint16]uint16
}

func (m *memModbus) ReadHoldingRegisters(_ context.Context, _ uint8, addr, qty uint16) ([]uint16, error) {
	m.reads++
	out := make([]uint16, qty)
	for i := range qty {
		out[i] = m.holding[addr+i]
	}
	return out, nil
}

func (m *memModbus) ReadInputRegisters(ctx context.Context, slaveID uint8, addr, qty uint16) ([]uint16, error) {
	return m.ReadHoldingRegisters(ctx, slaveID, addr, qty)
}

func (m *memModbus) WriteSingleRegister(_ context.Context, _ uint8, addr, val uint16) error {
	if m.writes == nil {
		m.writes = make(map[uint16]uint16)
	}
	m.writes[addr] = val
	m.holding[addr] = val
	return nil
}

func (m *memModbus) WriteMultipleRegisters(_ context.Context, _ uint8, addr uint16, vals []uint16) error {
	for i, v := range vals {
		_ = m.WriteSingleRegister(context.Background(), 1, addr+uint16(i), v)
	}
	return nil
}

func (m *memModbus) Close() error { return nil }

func TestRunnerBatchingDecodeAndWrite(t *testing.T) {
	defs := []RegisterDef{
		{
			Entity:  model.Entity{ID: "battery_temp", Component: model.ComponentSensor, Precision: model.IntPtr(1)},
			Address: 182,
			ValType: Uint16,
			Scale:   0.1,
			Offset:  -100,
		},
		{
			Entity:  model.Entity{ID: "battery_voltage", Component: model.ComponentSensor, Precision: model.IntPtr(2)},
			Address: 183,
			ValType: Uint16,
			Scale:   0.01,
		},
		{
			Entity:  model.Entity{ID: "battery_power", Component: model.ComponentSensor, Precision: model.IntPtr(0)},
			Address: 190,
			ValType: Int16,
		},
		{
			Entity:  model.Entity{ID: "max_charge_current", Component: model.ComponentNumber, Writable: true, Min: 0, Max: 185, Step: 1},
			Address: 210,
			ValType: Uint16,
		},
		{
			Entity:  model.Entity{ID: "work_mode", Component: model.ComponentSelect, Writable: true, Options: []string{"Selling First", "Zero Export to CT"}},
			Address: 244,
			ValType: Enum,
			EnumMap: map[uint16]string{0: "Selling First", 2: "Zero Export to CT"},
		},
	}

	runner := NewRunner(defs, 40, 10)
	bus := &memModbus{
		holding: map[uint16]uint16{
			182: 1245,   // (1245 * 0.1) - 100 = 24.5 C
			183: 5342,   // 53.42 V
			190: 0xFC18, // -1000 W (charging)
			210: 60,
			244: 2,
		},
	}

	reading, err := runner.Poll(context.Background(), bus, 1)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	// 182..190 coalesced into 1 block, 210 into 1 block, 244 into 1 block => 3 reads total.
	if bus.reads != 3 {
		t.Fatalf("expected 3 batched reads, got %d", bus.reads)
	}
	if reading.Values["battery_temp"] != 24.5 {
		t.Fatalf("battery_temp = %v, want 24.5", reading.Values["battery_temp"])
	}
	if reading.Values["battery_voltage"] != 53.42 {
		t.Fatalf("battery_voltage = %v, want 53.42", reading.Values["battery_voltage"])
	}
	if reading.Values["battery_power"] != float64(-1000) {
		t.Fatalf("battery_power = %v, want -1000", reading.Values["battery_power"])
	}
	if reading.Values["work_mode"] != "Zero Export to CT" {
		t.Fatalf("work_mode = %v, want Zero Export to CT", reading.Values["work_mode"])
	}

	// Write valid number and enum.
	if err := runner.Write(context.Background(), bus, 1, "max_charge_current", "85"); err != nil {
		t.Fatalf("Write number: %v", err)
	}
	if bus.writes[210] != 85 {
		t.Fatalf("wrote %d to reg 210, want 85", bus.writes[210])
	}
	if err := runner.Write(context.Background(), bus, 1, "work_mode", "Selling First"); err != nil {
		t.Fatalf("Write enum: %v", err)
	}
	if bus.writes[244] != 0 {
		t.Fatalf("wrote %d to reg 244, want 0", bus.writes[244])
	}

	// Reject out-of-range write.
	if err := runner.Write(context.Background(), bus, 1, "max_charge_current", 500); err == nil {
		t.Fatal("expected out-of-range error")
	}
}

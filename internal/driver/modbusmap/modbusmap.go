package modbusmap

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/transport/modbus"
)

// RegisterType distinguishes Modbus holding (0x03) vs input (0x04) registers.
type RegisterType uint8

const (
	Holding RegisterType = iota
	Input
)

// ValueType controls raw register decoding and encoding.
type ValueType uint8

const (
	Uint16 ValueType = iota
	Int16
	Uint32BE // high word at addr, low word at addr+1
	Uint32LE // low word at addr, high word at addr+1 (common on Deye/Sunsynk)
	Int32BE
	Int32LE
	Enum
	Bool
)

// RegisterDef binds a Modbus register (or pair) to a Home Assistant Entity.
type RegisterDef struct {
	Entity   model.Entity
	Address  uint16
	Length   uint16 // defaults to 1 (or 2 for 32-bit types)
	RegType  RegisterType
	ValType  ValueType
	Scale    float64           // defaults to 1.0
	Offset   float64           // applied after scaling: value = raw*scale + offset
	EnumMap  map[uint16]string // raw register value -> enum label
	BitMask  uint16            // optional mask applied before scaling/bool
	BitShift uint8
	WriteFC  uint8 // 0 defaults to 0x06 (single), 0x10 forces WriteMultipleRegisters
}

func (r RegisterDef) effectiveLen() uint16 {
	if r.Length > 0 {
		return r.Length
	}
	switch r.ValType {
	case Uint32BE, Uint32LE, Int32BE, Int32LE:
		return 2
	default:
		return 1
	}
}

func (r RegisterDef) effectiveScale() float64 {
	if r.Scale == 0 {
		return 1
	}
	return r.Scale
}

type readBlock struct {
	regType RegisterType
	start   uint16
	qty     uint16
	defs    []RegisterDef
}

// Runner executes batched Modbus polls and validated register writes for a RegisterDef table.
type Runner struct {
	defs         []RegisterDef
	byID         map[string]RegisterDef
	blocks       []readBlock
	maxBlockSize uint16
	maxGap       uint16
}

// NewRunner builds a batched register runner from a list of register definitions.
func NewRunner(defs []RegisterDef, maxBlockSize, maxGap uint16) *Runner {
	if maxBlockSize == 0 {
		maxBlockSize = 50
	}
	if maxGap == 0 {
		maxGap = 10
	}
	r := &Runner{
		defs:         make([]RegisterDef, len(defs)),
		byID:         make(map[string]RegisterDef, len(defs)),
		maxBlockSize: maxBlockSize,
		maxGap:       maxGap,
	}
	copy(r.defs, defs)
	for _, d := range defs {
		r.byID[d.Entity.ID] = d
	}
	r.blocks = buildBlocks(defs, maxBlockSize, maxGap)
	return r
}

func buildBlocks(defs []RegisterDef, maxBlockSize, maxGap uint16) []readBlock {
	sorted := make([]RegisterDef, len(defs))
	copy(sorted, defs)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].RegType != sorted[j].RegType {
			return sorted[i].RegType < sorted[j].RegType
		}
		return sorted[i].Address < sorted[j].Address
	})

	var blocks []readBlock
	for _, d := range sorted {
		dEnd := d.Address + d.effectiveLen()
		if len(blocks) == 0 {
			blocks = append(blocks, readBlock{
				regType: d.RegType,
				start:   d.Address,
				qty:     d.effectiveLen(),
				defs:    []RegisterDef{d},
			})
			continue
		}
		cur := &blocks[len(blocks)-1]
		curEnd := cur.start + cur.qty
		gap := int(d.Address) - int(curEnd)
		newQty := dEnd - cur.start
		if d.RegType == cur.regType && gap <= int(maxGap) && newQty <= maxBlockSize {
			if dEnd > curEnd {
				cur.qty = newQty
			}
			cur.defs = append(cur.defs, d)
		} else {
			blocks = append(blocks, readBlock{
				regType: d.RegType,
				start:   d.Address,
				qty:     d.effectiveLen(),
				defs:    []RegisterDef{d},
			})
		}
	}
	return blocks
}

// Entities returns all entity descriptors defined in this register map.
func (r *Runner) Entities() []model.Entity {
	out := make([]model.Entity, len(r.defs))
	for i, d := range r.defs {
		out[i] = d.Entity
	}
	return out
}

// Poll reads all coalesced register blocks and decodes them into a Reading.
func (r *Runner) Poll(ctx context.Context, client modbus.Client, slaveID uint8) (model.Reading, error) {
	values := make(map[string]any, len(r.defs))
	for _, blk := range r.blocks {
		var (
			regs []uint16
			err  error
		)
		if blk.regType == Input {
			regs, err = client.ReadInputRegisters(ctx, slaveID, blk.start, blk.qty)
		} else {
			regs, err = client.ReadHoldingRegisters(ctx, slaveID, blk.start, blk.qty)
		}
		if err != nil {
			return model.Reading{}, fmt.Errorf("read block addr=%d qty=%d: %w", blk.start, blk.qty, err)
		}
		for _, d := range blk.defs {
			off := int(d.Address - blk.start)
			n := int(d.effectiveLen())
			if off < 0 || off+n > len(regs) {
				continue
			}
			values[d.Entity.ID] = decodeValue(d, regs[off:off+n])
		}
	}
	return model.Reading{
		Timestamp: time.Now().UTC(),
		Values:    values,
	}, nil
}

// Write validates and encodes a command value for entityID and writes it to the device.
func (r *Runner) Write(ctx context.Context, client modbus.Client, slaveID uint8, entityID string, value any) error {
	d, ok := r.byID[entityID]
	if !ok {
		return fmt.Errorf("unknown entity %q", entityID)
	}
	if !d.Entity.Writable {
		return fmt.Errorf("entity %q is read-only", entityID)
	}
	if d.RegType == Input {
		return fmt.Errorf("entity %q maps to read-only input register", entityID)
	}

	raw, err := encodeValue(d, value)
	if err != nil {
		return fmt.Errorf("encode %q: %w", entityID, err)
	}
	if d.WriteFC == 0x10 {
		return client.WriteMultipleRegisters(ctx, slaveID, d.Address, []uint16{raw})
	}
	return client.WriteSingleRegister(ctx, slaveID, d.Address, raw)
}

// ReadASCII reads a packed big-endian ASCII string from holding registers.
func ReadASCII(ctx context.Context, client modbus.Client, slaveID uint8, addr, qty uint16) (string, error) {
	regs, err := client.ReadHoldingRegisters(ctx, slaveID, addr, qty)
	if err != nil {
		return "", err
	}
	buf := make([]byte, 0, len(regs)*2)
	for _, reg := range regs {
		hi := byte(reg >> 8)
		lo := byte(reg & 0xFF)
		if hi >= 0x20 && hi <= 0x7E {
			buf = append(buf, hi)
		}
		if lo >= 0x20 && lo <= 0x7E {
			buf = append(buf, lo)
		}
	}
	return strings.TrimSpace(string(buf)), nil
}

func decodeValue(d RegisterDef, regs []uint16) any {
	scale := d.effectiveScale()
	r0 := regs[0]
	if d.BitMask != 0 {
		r0 = (r0 & d.BitMask) >> d.BitShift
	}

	switch d.ValType {
	case Bool:
		return r0 != 0
	case Enum:
		if label, ok := d.EnumMap[r0]; ok {
			return label
		}
		return fmt.Sprintf("unknown_%d", r0)
	case Int16:
		return roundFloat(float64(int16(r0))*scale+d.Offset, d.Entity.Precision)
	case Uint32BE:
		v := (uint32(regs[0]) << 16) | uint32(regs[1])
		return roundFloat(float64(v)*scale+d.Offset, d.Entity.Precision)
	case Uint32LE:
		v := (uint32(regs[1]) << 16) | uint32(regs[0])
		return roundFloat(float64(v)*scale+d.Offset, d.Entity.Precision)
	case Int32BE:
		v := int32((uint32(regs[0]) << 16) | uint32(regs[1]))
		return roundFloat(float64(v)*scale+d.Offset, d.Entity.Precision)
	case Int32LE:
		v := int32((uint32(regs[1]) << 16) | uint32(regs[0]))
		return roundFloat(float64(v)*scale+d.Offset, d.Entity.Precision)
	default: // Uint16
		return roundFloat(float64(r0)*scale+d.Offset, d.Entity.Precision)
	}
}

func encodeValue(d RegisterDef, val any) (uint16, error) {
	switch d.ValType {
	case Bool:
		b, err := parseBool(val)
		if err != nil {
			return 0, err
		}
		if b {
			return 1, nil
		}
		return 0, nil
	case Enum:
		s := strings.TrimSpace(fmt.Sprint(val))
		for code, label := range d.EnumMap {
			if strings.EqualFold(label, s) {
				return code, nil
			}
		}
		return 0, fmt.Errorf("invalid option %q", s)
	case Uint16, Int16:
		f, err := parseFloat(val)
		if err != nil {
			return 0, err
		}
		if d.Entity.Max > d.Entity.Min {
			if f < d.Entity.Min || f > d.Entity.Max {
				return 0, fmt.Errorf("value %.2f out of range [%.2f, %.2f]", f, d.Entity.Min, d.Entity.Max)
			}
		}
		raw := math.Round((f - d.Offset) / d.effectiveScale())
		if d.ValType == Int16 {
			return uint16(int16(raw)), nil
		}
		if raw < 0 || raw > 65535 {
			return 0, fmt.Errorf("encoded register value %.0f out of uint16 range", raw)
		}
		return uint16(raw), nil
	default:
		return 0, fmt.Errorf("writing value type %d is not supported", d.ValType)
	}
}

func roundFloat(v float64, prec *int) float64 {
	p := 2
	if prec != nil {
		p = *prec
	}
	pow := math.Pow(10, float64(p))
	return math.Round(v*pow) / pow
}

func parseFloat(val any) (float64, error) {
	switch v := val.(type) {
	case float64:
		return v, nil
	case float32:
		return float64(v), nil
	case int:
		return float64(v), nil
	case int64:
		return float64(v), nil
	case string:
		return strconv.ParseFloat(strings.TrimSpace(v), 64)
	default:
		return strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(val)), 64)
	}
}

func parseBool(val any) (bool, error) {
	switch v := val.(type) {
	case bool:
		return v, nil
	case float64:
		return v != 0, nil
	case int:
		return v != 0, nil
	case string:
		switch strings.ToUpper(strings.TrimSpace(v)) {
		case "ON", "TRUE", "1", "YES":
			return true, nil
		case "OFF", "FALSE", "0", "NO":
			return false, nil
		}
	}
	return false, fmt.Errorf("cannot parse %v as boolean", val)
}

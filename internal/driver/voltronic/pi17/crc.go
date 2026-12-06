package pi17

// CRC16 calculates the Voltronic/MPP Solar CRC-16/XMODEM checksum with
// reserved byte escaping (0x0A, 0x0D, 0x28 are incremented by 1).
func CRC16(data []byte) [2]byte {
	var crc uint16
	for _, b := range data {
		crc ^= uint16(b) << 8
		for i := 0; i < 8; i++ {
			if (crc & 0x8000) != 0 {
				crc = (crc << 1) ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	high := escapeCRCByte(byte(crc >> 8))
	low := escapeCRCByte(byte(crc & 0xFF))
	return [2]byte{high, low}
}

func escapeCRCByte(b byte) byte {
	switch b {
	case 0x0A, 0x0D, 0x28:
		return b + 1
	default:
		return b
	}
}

// EnergyChecksum computes the low 8 bits of the ASCII byte sum of prefix
// (used by ^P010EYyyyynnn, ^P012EMyyyymmnnn, ^P014EDyyyymmddnnn, ^P016EHyyyymmddhhnnn).
func EnergyChecksum(prefix string) uint8 {
	var sum uint32
	for i := 0; i < len(prefix); i++ {
		sum += uint32(prefix[i])
	}
	return uint8(sum & 0xFF)
}

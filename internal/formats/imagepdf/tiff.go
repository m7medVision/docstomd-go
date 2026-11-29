package imagepdf

import "encoding/binary"

// hasNextDirectory reports whether the first image directory of a TIFF links
// to another one. An unreadable header is left to the decoder to reject.
func hasNextDirectory(data []byte) bool {
	if len(data) < 8 {
		return false
	}
	var order binary.ByteOrder
	switch string(data[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return false
	}
	ifd := int64(order.Uint32(data[4:]))
	if ifd+2 > int64(len(data)) {
		return false
	}
	next := ifd + 2 + 12*int64(order.Uint16(data[ifd:]))
	if next+4 > int64(len(data)) {
		return false
	}
	return order.Uint32(data[next:]) != 0
}

package imagepdf

import (
	"bytes"
	"encoding/binary"
)

type jpegMeta struct {
	orientation int
	adobe       bool
}

// readJPEGMeta reads the EXIF orientation (1 when absent or unreadable) and
// whether an Adobe APP14 segment is present, from the segments before the
// first scan.
func readJPEGMeta(data []byte) jpegMeta {
	meta := jpegMeta{orientation: 1}
	for i := 2; i+4 <= len(data); {
		if data[i] != 0xFF {
			break
		}
		marker := data[i+1]
		if marker == 0xFF {
			i++
			continue
		}
		if marker == 0xDA || marker == 0xD9 {
			break
		}
		if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			i += 2
			continue
		}
		end := i + 2 + int(binary.BigEndian.Uint16(data[i+2:]))
		if end > len(data) || end < i+4 {
			break
		}
		payload := data[i+4 : end]
		switch {
		case marker == 0xE1 && bytes.HasPrefix(payload, []byte("Exif\x00\x00")):
			if o := exifOrientation(payload[6:]); o != 0 {
				meta.orientation = o
			}
		case marker == 0xEE && bytes.HasPrefix(payload, []byte("Adobe")):
			meta.adobe = true
		}
		i = end
	}
	return meta
}

// exifOrientation reads tag 0x0112 from IFD0 of a TIFF-structured EXIF
// payload; 0 means absent, unreadable or out of range.
func exifOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 0
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	if order.Uint16(tiff[2:]) != 42 {
		return 0
	}
	ifd := int64(order.Uint32(tiff[4:]))
	if ifd+2 > int64(len(tiff)) {
		return 0
	}
	count := int64(order.Uint16(tiff[ifd:]))
	for k := range count {
		entry := ifd + 2 + 12*k
		if entry+12 > int64(len(tiff)) {
			return 0
		}
		if order.Uint16(tiff[entry:]) != 0x0112 {
			continue
		}
		if order.Uint16(tiff[entry+2:]) != 3 {
			return 0
		}
		if o := int(order.Uint16(tiff[entry+8:])); o >= 1 && o <= 8 {
			return o
		}
		return 0
	}
	return 0
}

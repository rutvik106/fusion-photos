package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"strconv"
	"strings"
)

const exifReadLimit int64 = 512 * 1024

func validGPSPair(lat, lon float64) bool {
	if math.IsNaN(lat) || math.IsInf(lat, 0) || math.IsNaN(lon) || math.IsInf(lon, 0) {
		return false
	}
	if lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return false
	}
	if lat == 0 && lon == 0 {
		return false
	}
	return true
}

func manifestFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		f := float64(n)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func manifestNeedsLocation(m map[string]any) bool {
	if m == nil {
		return false
	}
	lat, okLat := manifestFloat(m["latitude"])
	lon, okLon := manifestFloat(m["longitude"])
	if !okLat || !okLon {
		return true
	}
	return !validGPSPair(lat, lon)
}

// extractExifGPS locates TIFF/EXIF metadata in a JPEG, WebP, or TIFF byte prefix
// and returns decimal GPS latitude/longitude if valid tags are present.
func extractExifGPS(prefix []byte) (lat, lon float64, ok bool) {
	tiff := locateExifTIFF(prefix)
	if len(tiff) < 8 {
		return 0, 0, false
	}
	return parseTIFFGPS(tiff)
}

func locateExifTIFF(b []byte) []byte {
	if len(b) < 12 {
		return nil
	}
	if isTIFFHeader(b) {
		return b
	}
	// JPEG SOI (FF D8): walk segments for APP1 "Exif\x00\x00"
	if b[0] == 0xFF && b[1] == 0xD8 {
		pos := 2
		for pos+4 <= len(b) {
			if b[pos] != 0xFF {
				break
			}
			for pos < len(b) && b[pos] == 0xFF {
				pos++
			}
			if pos >= len(b) {
				break
			}
			marker := b[pos]
			pos++
			if marker == 0xDA || marker == 0xD9 {
				break
			}
			if marker == 0x00 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
				continue
			}
			if pos+2 > len(b) {
				break
			}
			segLen := int(binary.BigEndian.Uint16(b[pos : pos+2]))
			if segLen < 2 || pos+segLen > len(b) {
				break
			}
			if marker == 0xE1 && segLen >= 8 {
				payload := b[pos+2 : pos+segLen]
				if bytes.HasPrefix(payload, []byte("Exif\x00\x00")) && len(payload) > 6 && isTIFFHeader(payload[6:]) {
					return payload[6:]
				}
			}
			pos += segLen
		}
	}
	// WebP container: RIFF <size> WEBP chunks
	if len(b) >= 20 && string(b[0:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
		pos := 12
		for pos+8 <= len(b) {
			fourcc := string(b[pos : pos+4])
			chunkSize := int(binary.LittleEndian.Uint32(b[pos+4 : pos+8]))
			dataStart := pos + 8
			if chunkSize < 0 || dataStart+chunkSize > len(b) {
				break
			}
			if fourcc == "EXIF" {
				chunk := b[dataStart : dataStart+chunkSize]
				if bytes.HasPrefix(chunk, []byte("Exif\x00\x00")) {
					chunk = chunk[6:]
				}
				if isTIFFHeader(chunk) {
					return chunk
				}
			}
			padded := chunkSize + (chunkSize & 1)
			pos = dataStart + padded
		}
	}
	return nil
}

func isTIFFHeader(b []byte) bool {
	if len(b) < 8 {
		return false
	}
	return (b[0] == 'I' && b[1] == 'I' && b[2] == 42 && b[3] == 0) ||
		(b[0] == 'M' && b[1] == 'M' && b[2] == 0 && b[3] == 42)
}

func parseTIFFGPS(tiff []byte) (float64, float64, bool) {
	var order binary.ByteOrder
	switch {
	case tiff[0] == 'I' && tiff[1] == 'I':
		order = binary.LittleEndian
	case tiff[0] == 'M' && tiff[1] == 'M':
		order = binary.BigEndian
	default:
		return 0, 0, false
	}
	ifd0 := int(order.Uint32(tiff[4:8]))
	if ifd0 < 8 || ifd0+2 > len(tiff) {
		return 0, 0, false
	}

	var gpsIFD int
	n0 := int(order.Uint16(tiff[ifd0 : ifd0+2]))
	for i := 0; i < n0; i++ {
		eOff := ifd0 + 2 + i*12
		if eOff+12 > len(tiff) {
			break
		}
		tag := order.Uint16(tiff[eOff : eOff+2])
		count := order.Uint32(tiff[eOff+4 : eOff+8])
		if tag == 0x8825 && count >= 1 {
			gpsIFD = int(order.Uint32(tiff[eOff+8 : eOff+12]))
			break
		}
	}
	if gpsIFD < 8 || gpsIFD+2 > len(tiff) {
		return 0, 0, false
	}

	var latRef, lonRef string
	var latVal, lonVal float64
	var haveLat, haveLon bool

	nGPS := int(order.Uint16(tiff[gpsIFD : gpsIFD+2]))
	for i := 0; i < nGPS; i++ {
		eOff := gpsIFD + 2 + i*12
		if eOff+12 > len(tiff) {
			break
		}
		tag := order.Uint16(tiff[eOff : eOff+2])
		typ := order.Uint16(tiff[eOff+2 : eOff+4])
		count := int(order.Uint32(tiff[eOff+4 : eOff+8]))
		switch tag {
		case 1:
			latRef = readTIFFASCII(tiff, order, typ, count, eOff+8)
		case 2:
			dataOff := int(order.Uint32(tiff[eOff+8 : eOff+12]))
			if v, ok := readTIFFDMSRationals(tiff, order, typ, count, dataOff); ok {
				latVal, haveLat = v, true
			}
		case 3:
			lonRef = readTIFFASCII(tiff, order, typ, count, eOff+8)
		case 4:
			dataOff := int(order.Uint32(tiff[eOff+8 : eOff+12]))
			if v, ok := readTIFFDMSRationals(tiff, order, typ, count, dataOff); ok {
				lonVal, haveLon = v, true
			}
		}
	}
	if !haveLat || !haveLon {
		return 0, 0, false
	}
	if strings.EqualFold(latRef, "S") {
		latVal = -math.Abs(latVal)
	}
	if strings.EqualFold(lonRef, "W") {
		lonVal = -math.Abs(lonVal)
	}
	if !validGPSPair(latVal, lonVal) {
		return 0, 0, false
	}
	return latVal, lonVal, true
}

func readTIFFASCII(tiff []byte, order binary.ByteOrder, typ uint16, count int, valFieldOff int) string {
	if typ != 2 || count <= 0 || count > 64 {
		return ""
	}
	start := valFieldOff
	if count > 4 {
		if valFieldOff+4 > len(tiff) {
			return ""
		}
		start = int(order.Uint32(tiff[valFieldOff : valFieldOff+4]))
	}
	if start < 0 || start+count > len(tiff) {
		return ""
	}
	raw := string(tiff[start : start+count])
	return strings.TrimSpace(strings.TrimRight(raw, "\x00"))
}

func readTIFFDMSRationals(tiff []byte, order binary.ByteOrder, typ uint16, count int, dataOff int) (float64, bool) {
	if (typ != 5 && typ != 10) || count < 1 || count > 3 {
		return 0, false
	}
	if dataOff < 0 || dataOff+count*8 > len(tiff) {
		return 0, false
	}
	var vals [3]float64
	for i := 0; i < count; i++ {
		off := dataOff + i*8
		var num, den float64
		if typ == 5 {
			num = float64(order.Uint32(tiff[off : off+4]))
			den = float64(order.Uint32(tiff[off+4 : off+8]))
		} else {
			num = float64(int32(order.Uint32(tiff[off : off+4])))
			den = float64(int32(order.Uint32(tiff[off+4 : off+8])))
		}
		if den == 0 {
			return 0, false
		}
		v := num / den
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		vals[i] = v
	}
	return math.Abs(vals[0]) + vals[1]/60.0 + vals[2]/3600.0, true
}

func formatGPSDisplay(lat, lon float64) string {
	return strconv.FormatFloat(lat, 'f', 5, 64) + ", " + strconv.FormatFloat(lon, 'f', 5, 64)
}

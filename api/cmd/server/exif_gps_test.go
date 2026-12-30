package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func buildTestJPEGWithGPS(t *testing.T, order binary.ByteOrder, latDeg, latMin, latSecTimes100 uint32, latRef string, lonDeg, lonMin, lonSecTimes100 uint32, lonRef string) []byte {
	t.Helper()
	tiff := make([]byte, 256)
	if order == binary.LittleEndian {
		copy(tiff[0:2], "II")
	} else {
		copy(tiff[0:2], "MM")
	}
	order.PutUint16(tiff[2:4], 42)
	order.PutUint32(tiff[4:8], 8)

	ifd0 := 8
	order.PutUint16(tiff[ifd0:ifd0+2], 1)
	gpsIFD := ifd0 + 2 + 12 + 4
	order.PutUint16(tiff[ifd0+2:ifd0+4], 0x8825)
	order.PutUint16(tiff[ifd0+4:ifd0+6], 4)
	order.PutUint32(tiff[ifd0+6:ifd0+10], 1)
	order.PutUint32(tiff[ifd0+10:ifd0+14], uint32(gpsIFD))

	dataOff := gpsIFD + 2 + 4*12 + 4
	order.PutUint16(tiff[gpsIFD:gpsIFD+2], 4)

	writeASCII := func(eOff int, tag uint16, s string) {
		order.PutUint16(tiff[eOff:eOff+2], tag)
		order.PutUint16(tiff[eOff+2:eOff+4], 2)
		order.PutUint32(tiff[eOff+4:eOff+8], uint32(len(s)+1))
		copy(tiff[eOff+8:eOff+12], s+"\x00")
	}
	writeRatPtr := func(eOff int, tag uint16, ptr uint32) {
		order.PutUint16(tiff[eOff:eOff+2], tag)
		order.PutUint16(tiff[eOff+2:eOff+4], 5)
		order.PutUint32(tiff[eOff+4:eOff+8], 3)
		order.PutUint32(tiff[eOff+8:eOff+12], ptr)
	}
	writeDMS := func(off int, d, m, s100 uint32) {
		order.PutUint32(tiff[off:off+4], d)
		order.PutUint32(tiff[off+4:off+8], 1)
		order.PutUint32(tiff[off+8:off+12], m)
		order.PutUint32(tiff[off+12:off+16], 1)
		order.PutUint32(tiff[off+16:off+20], s100)
		order.PutUint32(tiff[off+20:off+24], 100)
	}

	writeASCII(gpsIFD+2, 1, latRef)
	writeRatPtr(gpsIFD+14, 2, uint32(dataOff))
	writeASCII(gpsIFD+26, 3, lonRef)
	writeRatPtr(gpsIFD+38, 4, uint32(dataOff+24))

	writeDMS(dataOff, latDeg, latMin, latSecTimes100)
	writeDMS(dataOff+24, lonDeg, lonMin, lonSecTimes100)

	tiffLen := dataOff + 48
	var out bytes.Buffer
	out.Write([]byte{0xFF, 0xD8, 0xFF, 0xE1})
	segLen := make([]byte, 2)
	binary.BigEndian.PutUint16(segLen, uint16(2+6+tiffLen))
	out.Write(segLen)
	out.WriteString("Exif\x00\x00")
	out.Write(tiff[:tiffLen])
	out.Write([]byte{0xFF, 0xD9})
	return out.Bytes()
}

func TestExtractExifGPS(t *testing.T) {
	jpgLE := buildTestJPEGWithGPS(t, binary.LittleEndian, 19, 4, 3360, "N", 72, 52, 3972, "E")
	lat, lon, ok := extractExifGPS(jpgLE)
	if !ok {
		t.Fatalf("expected GPS from little-endian JPEG")
	}
	if math.Abs(lat-19.0760) > 1e-4 || math.Abs(lon-72.8777) > 1e-4 {
		t.Fatalf("unexpected coords: %f, %f", lat, lon)
	}

	jpgBE := buildTestJPEGWithGPS(t, binary.BigEndian, 33, 52, 408, "S", 122, 25, 984, "W")
	lat, lon, ok = extractExifGPS(jpgBE)
	if !ok {
		t.Fatalf("expected GPS from big-endian JPEG")
	}
	if math.Abs(lat-(-33.8678)) > 1e-4 || math.Abs(lon-(-122.4194)) > 1e-4 {
		t.Fatalf("unexpected BE coords: %f, %f", lat, lon)
	}

	nullIsland := buildTestJPEGWithGPS(t, binary.LittleEndian, 0, 0, 0, "N", 0, 0, 0, "E")
	if _, _, ok := extractExifGPS(nullIsland); ok {
		t.Fatalf("null island (0,0) should be rejected")
	}

	if _, _, ok := extractExifGPS([]byte("not an image")); ok {
		t.Fatalf("garbage bytes should not extract GPS")
	}
}

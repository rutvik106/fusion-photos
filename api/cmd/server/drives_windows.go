//go:build windows

package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procGetLogicalDriveStrsW = kernel32.NewProc("GetLogicalDriveStringsW")
	procGetDriveTypeW        = kernel32.NewProc("GetDriveTypeW")
	procGetVolumeInfoW       = kernel32.NewProc("GetVolumeInformationW")
	procGetDiskFreeSpaceExW  = kernel32.NewProc("GetDiskFreeSpaceExW")
)

const (
	driveRemovable = 2
	driveFixed     = 3
	driveRemote    = 4
)

func fsSpace(path string) (int64, int64, error) {
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var freeAvail, totalBytes, totalFree uint64
	r1, _, callErr := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(ptr)),
		uintptr(unsafe.Pointer(&freeAvail)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if r1 == 0 {
		return 0, 0, callErr
	}
	return int64(totalBytes), int64(freeAvail), nil
}

func listHostDrives() []hostDrive {
	var drives []hostDrive
	buf := make([]uint16, 256)
	n, _, _ := procGetLogicalDriveStrsW.Call(uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])))
	if n == 0 {
		return drives
	}

	var cur []uint16
	for i := 0; i < int(n); i++ {
		if buf[i] == 0 {
			if len(cur) == 0 {
				break
			}
			root := syscall.UTF16ToString(cur)
			cur = nil
			pPtr, err := syscall.UTF16PtrFromString(root)
			if err != nil {
				continue
			}
			dt, _, _ := procGetDriveTypeW.Call(uintptr(unsafe.Pointer(pPtr)))
			kind := ""
			switch dt {
			case driveRemovable:
				kind = "external"
			case driveFixed:
				kind = "internal"
			case driveRemote:
				kind = "network"
			default:
				continue
			}
			label := volumeLabel(pPtr)
			display := strings.TrimSuffix(root, `\`)
			if label != "" {
				display = fmt.Sprintf("%s (%s)", label, display)
			}
			total, free, _ := fsSpace(root)
			suggested := filepath.Join(root, "FusionPhotos")
			drives = append(drives, hostDrive{
				Path:            root,
				Name:            display,
				Kind:            kind,
				TotalBytes:      total,
				FreeBytes:       free,
				Writable:        probeDirWritable(root),
				HasExistingData: hasFusionMarker(root) || hasFusionMarker(suggested),
				SuggestedPath:   suggested,
			})
			continue
		}
		cur = append(cur, buf[i])
	}
	return drives
}

func volumeLabel(rootPtr *uint16) string {
	volName := make([]uint16, 256)
	r1, _, _ := procGetVolumeInfoW.Call(
		uintptr(unsafe.Pointer(rootPtr)),
		uintptr(unsafe.Pointer(&volName[0])),
		uintptr(len(volName)),
		0, 0, 0, 0, 0,
	)
	if r1 == 0 {
		return ""
	}
	return syscall.UTF16ToString(volName)
}

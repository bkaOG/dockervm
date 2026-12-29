// Package disk computes the GPT partition layout of a VM image and builds
// the image file itself using rootless tools (sfdisk, mkfs.ext4, mkfs.vfat,
// mtools, qemu-img).
package disk

import (
	"crypto/rand"
	"fmt"
	"strings"
)

const (
	// SectorSize is the logical sector size used throughout the layout.
	SectorSize = 512
	// MiB is one mebibyte in bytes.
	MiB = 1024 * 1024

	// ESPTypeGUID is the GPT type GUID of an EFI System Partition.
	ESPTypeGUID = "C12A7328-F81F-11D2-BA4B-00A0C93EC93B"
	// LinuxFSTypeGUID is the GPT type GUID of a Linux filesystem partition.
	LinuxFSTypeGUID = "0FC63DAF-8483-4772-8E79-3D69D8477DE4"
)

// Layout describes the byte-level partition layout of a disk image.
type Layout struct {
	TotalBytes int64
	ESPBytes   int64
	ESPStart   int64 // byte offset of the ESP
	RootStart  int64 // byte offset of the root filesystem
	RootBytes  int64

	DiskUUID string
	ESPUUID  string
	RootUUID string
}

// NewUUID returns a random RFC 4122 version 4 UUID.
func NewUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

func alignUp(v, align int64) int64 {
	return (v + align - 1) / align * align
}

func alignDown(v, align int64) int64 {
	return v / align * align
}

// ComputeLayout derives a 1 MiB-aligned GPT layout: 1 MiB of GPT header
// space, then the ESP, then the root filesystem filling the rest of the disk
// minus 1 MiB at the end (backup GPT header + alignment slack).
func ComputeLayout(totalBytes, espBytes int64, diskUUID, espUUID, rootUUID string) (*Layout, error) {
	if totalBytes <= 0 {
		return nil, fmt.Errorf("disk size must be positive, got %d", totalBytes)
	}
	if espBytes < 16*MiB {
		return nil, fmt.Errorf("ESP size must be at least 16MiB, got %d", espBytes)
	}
	l := &Layout{
		TotalBytes: alignDown(totalBytes, MiB),
		ESPBytes:   alignUp(espBytes, MiB),
		ESPStart:   1 * MiB,
		DiskUUID:   diskUUID,
		ESPUUID:    espUUID,
		RootUUID:   rootUUID,
	}
	l.RootStart = alignUp(l.ESPStart+l.ESPBytes, MiB)
	l.RootBytes = alignDown(l.TotalBytes-l.RootStart-MiB, MiB)
	if l.RootBytes < 4*MiB {
		return nil, fmt.Errorf("disk size %d too small: need at least %d bytes for a %d-byte ESP plus a 4MiB root filesystem",
			totalBytes, l.RootStart+MiB+4*MiB, l.ESPBytes)
	}
	return l, nil
}

// RootPARTUUID returns the root partition UUID in the lowercase dashed form
// accepted by the kernel's root=PARTUUID= parameter.
func (l *Layout) RootPARTUUID() string {
	return strings.ToLower(l.RootUUID)
}

// SFDiskScript renders the util-linux sfdisk script that creates this layout.
func (l *Layout) SFDiskScript() string {
	return fmt.Sprintf(`label: gpt
label-id: %s
unit: sectors

start=%d, size=%d, type=%s, uuid=%s, name="ESP"
start=%d, size=%d, type=%s, uuid=%s, name="root"
`,
		l.DiskUUID,
		l.ESPStart/SectorSize, l.ESPBytes/SectorSize, ESPTypeGUID, l.ESPUUID,
		l.RootStart/SectorSize, l.RootBytes/SectorSize, LinuxFSTypeGUID, l.RootUUID,
	)
}

package manifest

import (
	"testing"
	"time"
)

func TestSaveLoadRoundtrip(t *testing.T) {
	dir := t.TempDir()
	m := &Manifest{
		CreatedAt:          time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
		SourceImage:        "nginx:alpine",
		DiskSizeBytes:      2 << 30,
		ESPBytes:           128 << 20,
		Formats:            []string{"raw", "qcow2"},
		Files:              map[string]string{"raw": "disk.img", "qcow2": "disk.qcow2", "kernel": "vmlinuz"},
		RootPARTUUID:       "33333333-3333-4333-8333-333333333333",
		KernelCmdline:      "root=PARTUUID=abc rw",
		OwnershipPreserved: true,
	}
	if err := Save(dir, m); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if m.Version != Version {
		t.Errorf("Save did not set Version, got %d", m.Version)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.SourceImage != m.SourceImage || got.DiskSizeBytes != m.DiskSizeBytes {
		t.Errorf("roundtrip mismatch: %+v", got)
	}
	if got.Files["qcow2"] != "disk.qcow2" {
		t.Errorf("files roundtrip mismatch: %v", got.Files)
	}
	if !got.CreatedAt.Equal(m.CreatedAt) {
		t.Errorf("createdAt roundtrip mismatch: %v vs %v", got.CreatedAt, m.CreatedAt)
	}
}

func TestLoadMissing(t *testing.T) {
	if _, err := Load(t.TempDir()); err == nil {
		t.Error("expected error loading from empty dir")
	}
}

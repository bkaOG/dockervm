package disk

import (
	"strings"
	"testing"
)

const (
	testDiskUUID = "11111111-1111-4111-8111-111111111111"
	testESPUUID  = "22222222-2222-4222-8222-222222222222"
	testRootUUID = "33333333-3333-4333-8333-333333333333"
)

func TestComputeLayout(t *testing.T) {
	l, err := ComputeLayout(2<<30, 128<<20, testDiskUUID, testESPUUID, testRootUUID)
	if err != nil {
		t.Fatalf("ComputeLayout: %v", err)
	}
	if l.TotalBytes != 2<<30 {
		t.Errorf("TotalBytes = %d, want %d", l.TotalBytes, 2<<30)
	}
	if l.ESPStart != 1<<20 {
		t.Errorf("ESPStart = %d, want 1MiB", l.ESPStart)
	}
	if l.ESPBytes != 128<<20 {
		t.Errorf("ESPBytes = %d, want 128MiB", l.ESPBytes)
	}
	if l.RootStart != (1+128)<<20 {
		t.Errorf("RootStart = %d, want 129MiB", l.RootStart)
	}
	wantRoot := int64(2<<30) - int64(129<<20) - int64(1<<20)
	if l.RootBytes != wantRoot {
		t.Errorf("RootBytes = %d, want %d", l.RootBytes, wantRoot)
	}
	// Everything must be 1 MiB aligned.
	for name, v := range map[string]int64{
		"TotalBytes": l.TotalBytes, "ESPStart": l.ESPStart,
		"ESPBytes": l.ESPBytes, "RootStart": l.RootStart, "RootBytes": l.RootBytes,
	} {
		if v%MiB != 0 {
			t.Errorf("%s = %d is not 1MiB aligned", name, v)
		}
	}
	// Partitions must not overlap and must fit inside the disk.
	if l.ESPStart+l.ESPBytes > l.RootStart {
		t.Errorf("ESP overlaps root partition")
	}
	if l.RootStart+l.RootBytes > l.TotalBytes {
		t.Errorf("root partition exceeds disk size")
	}
}

func TestComputeLayoutErrors(t *testing.T) {
	if _, err := ComputeLayout(0, 128<<20, testDiskUUID, testESPUUID, testRootUUID); err == nil {
		t.Error("expected error for zero disk size")
	}
	if _, err := ComputeLayout(2<<30, 1<<20, testDiskUUID, testESPUUID, testRootUUID); err == nil {
		t.Error("expected error for tiny ESP")
	}
	if _, err := ComputeLayout(64<<20, 128<<20, testDiskUUID, testESPUUID, testRootUUID); err == nil {
		t.Error("expected error when ESP leaves no room for root")
	}
}

func TestSFDiskScript(t *testing.T) {
	l, err := ComputeLayout(2<<30, 128<<20, testDiskUUID, testESPUUID, testRootUUID)
	if err != nil {
		t.Fatalf("ComputeLayout: %v", err)
	}
	script := l.SFDiskScript()
	for _, want := range []string{
		"label: gpt",
		"label-id: " + testDiskUUID,
		"unit: sectors",
		"type=" + ESPTypeGUID + ", uuid=" + testESPUUID,
		"type=" + LinuxFSTypeGUID + ", uuid=" + testRootUUID,
		"start=2048",  // 1 MiB / 512
		"size=262144", // 128 MiB / 512
	} {
		if !strings.Contains(script, want) {
			t.Errorf("sfdisk script missing %q:\n%s", want, script)
		}
	}
	lines := strings.Split(strings.TrimSpace(script), "\n")
	if len(lines) != 7 { // 3 header + blank + 2 partitions + trailing trimmed
		t.Logf("script lines: %d", len(lines))
	}
}

func TestRootPARTUUID(t *testing.T) {
	l := &Layout{RootUUID: "ABCDEFAB-1234-4ABC-8DEF-ABCDEFABCDEF"}
	if got := l.RootPARTUUID(); got != "abcdefab-1234-4abc-8def-abcdefabcdef" {
		t.Errorf("RootPARTUUID = %q", got)
	}
}

func TestNewUUID(t *testing.T) {
	u1, err := NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	u2, err := NewUUID()
	if err != nil {
		t.Fatal(err)
	}
	if u1 == u2 {
		t.Error("two generated UUIDs are identical")
	}
	parts := strings.Split(u1, "-")
	if len(parts) != 5 {
		t.Errorf("UUID %q does not have 5 dash-separated groups", u1)
	}
	if len(parts[2]) != 4 || parts[2][0] != '4' {
		t.Errorf("UUID %q is not version 4", u1)
	}
}

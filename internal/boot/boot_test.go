package boot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKernelCmdline(t *testing.T) {
	got := KernelCmdline("abc-123", []string{"quiet", "loglevel=3"})
	want := "root=PARTUUID=abc-123 rootfstype=ext4 rw rootwait init=/dockervm-init console=ttyS0 quiet loglevel=3"
	if got != want {
		t.Errorf("KernelCmdline = %q, want %q", got, want)
	}
}

func TestLoaderConf(t *testing.T) {
	got := LoaderConf()
	for _, want := range []string{"default dockervm", "timeout 0"} {
		if !strings.Contains(got, want) {
			t.Errorf("LoaderConf missing %q: %q", want, got)
		}
	}
}

func TestEntryConf(t *testing.T) {
	got := EntryConf("root=PARTUUID=x rw", ESPInitramfs)
	for _, want := range []string{
		"title Dockervm",
		"linux /vmlinuz",
		"initrd /initramfs.img",
		"options root=PARTUUID=x rw",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("EntryConf missing %q:\n%s", want, got)
		}
	}

	withoutInitrd := EntryConf("root=PARTUUID=x rw", "")
	if strings.Contains(withoutInitrd, "initrd") {
		t.Errorf("EntryConf without initramfs should not have initrd line:\n%s", withoutInitrd)
	}
}

func TestFindKernelExplicit(t *testing.T) {
	dir := t.TempDir()
	k := filepath.Join(dir, "vmlinuz-test")
	if err := os.WriteFile(k, []byte("kernel"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := FindKernel(k)
	if err != nil {
		t.Fatalf("FindKernel: %v", err)
	}
	if got != k {
		t.Errorf("FindKernel = %q, want %q", got, k)
	}
	if _, err := FindKernel(filepath.Join(dir, "missing")); err == nil {
		t.Error("expected error for missing explicit kernel")
	}
}

func TestFindSystemdBootExplicit(t *testing.T) {
	dir := t.TempDir()
	b := filepath.Join(dir, "systemd-bootx64.efi")
	if err := os.WriteFile(b, []byte("boot"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := FindSystemdBoot(b)
	if err != nil {
		t.Fatalf("FindSystemdBoot: %v", err)
	}
	if got != b {
		t.Errorf("FindSystemdBoot = %q, want %q", got, b)
	}
	if _, err := FindSystemdBoot(filepath.Join(dir, "missing.efi")); err == nil {
		t.Error("expected error for missing explicit systemd-boot")
	}
}

func TestFindOVMFExplicit(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "OVMF.fd")
	if err := os.WriteFile(f, []byte("fw"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := FindOVMF(f)
	if err != nil {
		t.Fatalf("FindOVMF: %v", err)
	}
	if got != f {
		t.Errorf("FindOVMF = %q, want %q", got, f)
	}
}

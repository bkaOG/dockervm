package arch

import (
	"debug/elf"
	"os"
	"path/filepath"
	"testing"

	"github.com/bkaOG/dockervm/internal/testutil"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Arch
	}{
		{"x86_64", X86_64},
		{"amd64", X86_64},
		{"x64", X86_64},
		{"aarch64", AArch64},
		{"arm64", AArch64},
	} {
		got, err := Parse(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("Parse(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	if _, err := Parse("riscv64"); err == nil {
		t.Error("expected error for unsupported architecture")
	}
	got, err := Parse("")
	if err != nil || got != Host() {
		t.Errorf("Parse(\"\") = %q, %v; want host %q", got, err, Host())
	}
}

func TestNormalize(t *testing.T) {
	got, err := Normalize("", X86_64)
	if err != nil || got != X86_64 {
		t.Errorf("Normalize empty = %q, %v; want x86_64 fallback", got, err)
	}
	got, err = Normalize("arm64", X86_64)
	if err != nil || got != AArch64 {
		t.Errorf("Normalize arm64 = %q, %v; want aarch64", got, err)
	}
}

func TestArchSpecificValues(t *testing.T) {
	if X86_64.ESPBootPath() != "/EFI/BOOT/BOOTX64.EFI" {
		t.Errorf("x86_64 ESPBootPath = %q", X86_64.ESPBootPath())
	}
	if AArch64.ESPBootPath() != "/EFI/BOOT/BOOTAA64.EFI" {
		t.Errorf("aarch64 ESPBootPath = %q", AArch64.ESPBootPath())
	}
	if X86_64.Console() != "ttyS0" || AArch64.Console() != "ttyAMA0" {
		t.Errorf("consoles = %q/%q", X86_64.Console(), AArch64.Console())
	}
	if X86_64.QEMUBinary() != "qemu-system-x86_64" || AArch64.QEMUBinary() != "qemu-system-aarch64" {
		t.Errorf("binaries = %q/%q", X86_64.QEMUBinary(), AArch64.QEMUBinary())
	}
	if X86_64.QEMUMachine() != "q35" || AArch64.QEMUMachine() != "virt" {
		t.Errorf("machines = %q/%q", X86_64.QEMUMachine(), AArch64.QEMUMachine())
	}
	if X86_64.ELFMachine() != elf.EM_X86_64 || AArch64.ELFMachine() != elf.EM_AARCH64 {
		t.Errorf("ELF machines = %v/%v", X86_64.ELFMachine(), AArch64.ELFMachine())
	}
	foundAA64 := false
	for _, c := range AArch64.SystemdBootCandidates() {
		if filepath.Base(c) == "systemd-bootaa64.efi" {
			foundAA64 = true
		}
	}
	if !foundAA64 {
		t.Error("aarch64 systemd-boot candidates missing systemd-bootaa64.efi")
	}
	foundAAVMF := false
	for _, c := range AArch64.OVMFCandidates() {
		if filepath.Base(c) == "AAVMF_CODE.fd" {
			foundAAVMF = true
		}
	}
	if !foundAAVMF {
		t.Error("aarch64 OVMF candidates missing AAVMF_CODE.fd")
	}
	// Arch Linux ships OVMF at /usr/share/ovmf/x64/OVMF_CODE.fd.
	foundArch := false
	for _, c := range X86_64.OVMFCandidates() {
		if c == "/usr/share/ovmf/x64/OVMF_CODE.fd" {
			foundArch = true
		}
	}
	if !foundArch {
		t.Error("x86_64 OVMF candidates missing the Arch Linux path /usr/share/ovmf/x64/OVMF_CODE.fd")
	}
}

func TestKernelCandidates(t *testing.T) {
	x86 := X86_64.KernelCandidates("6.1.0")
	if x86[0] != "/boot/vmlinuz-6.1.0" {
		t.Errorf("x86_64 first candidate = %q", x86[0])
	}
	aa64 := AArch64.KernelCandidates("6.1.0")
	if aa64[0] != "/boot/vmlinuz-6.1.0" || aa64[1] != "/boot/Image-6.1.0" {
		t.Errorf("aarch64 candidates = %v", aa64)
	}
	foundImage := false
	for _, c := range AArch64.KernelCandidates("") {
		if c == "/boot/Image" {
			foundImage = true
		}
	}
	if !foundImage {
		t.Error("aarch64 candidates without release missing /boot/Image")
	}
}

func TestCheckBinaryArch(t *testing.T) {
	dir := t.TempDir()
	x86Bin := filepath.Join(dir, "init-x86")
	aa64Bin := filepath.Join(dir, "init-aa64")
	testutil.WriteTestELFMachine(t, x86Bin, 1, uint16(elf.EM_X86_64))
	testutil.WriteTestELFMachine(t, aa64Bin, 1, uint16(elf.EM_AARCH64))

	if err := CheckBinaryArch(x86Bin, X86_64); err != nil {
		t.Errorf("x86-64 binary vs x86_64 target: %v", err)
	}
	if err := CheckBinaryArch(aa64Bin, AArch64); err != nil {
		t.Errorf("aarch64 binary vs aarch64 target: %v", err)
	}
	if err := CheckBinaryArch(x86Bin, AArch64); err == nil {
		t.Error("expected arch mismatch error for x86-64 binary vs aarch64 target")
	}
	if err := CheckBinaryArch(aa64Bin, X86_64); err == nil {
		t.Error("expected arch mismatch error for aarch64 binary vs x86_64 target")
	}
	notELF := filepath.Join(dir, "script.sh")
	if err := os.WriteFile(notELF, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CheckBinaryArch(notELF, X86_64); err == nil {
		t.Error("expected error for non-ELF file")
	}
}

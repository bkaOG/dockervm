// Package arch defines the target CPU architectures dockervm can build VM
// images for, and centralizes every architecture-specific value (ESP boot
// path, bootloader/firmware candidates, kernel console, QEMU binary and
// machine type) so the rest of the codebase stays arch-neutral.
package arch

import (
	"debug/elf"
	"fmt"
	"runtime"
)

// Arch is a target CPU architecture.
type Arch string

const (
	// X86_64 is the 64-bit x86 target (BOOTX64.EFI, q35, ttyS0).
	X86_64 Arch = "x86_64"
	// AArch64 is the 64-bit ARM target (BOOTAA64.EFI, virt, ttyAMA0).
	AArch64 Arch = "aarch64"
)

// Parse normalizes a user-provided architecture string into an Arch.
// Accepted values: "x86_64"/"amd64" and "aarch64"/"arm64". An empty
// string selects the architecture of the machine running this binary.
func Parse(s string) (Arch, error) {
	switch s {
	case "", "x86_64", "amd64", "x64":
		if s == "" {
			return Host(), nil
		}
		return X86_64, nil
	case "aarch64", "arm64":
		return AArch64, nil
	default:
		return "", fmt.Errorf("unsupported architecture %q (want x86_64 or aarch64)", s)
	}
}

// Normalize parses s, falling back to def when s is empty. Used when
// reading manifests written by older versions that predate the arch field.
func Normalize(s string, def Arch) (Arch, error) {
	if s == "" {
		return def, nil
	}
	return Parse(s)
}

// Host returns the architecture of the machine running this binary.
func Host() Arch {
	switch runtime.GOARCH {
	case "amd64":
		return X86_64
	case "arm64":
		return AArch64
	default:
		return X86_64
	}
}

// Valid reports whether a is a supported target architecture.
func (a Arch) Valid() bool {
	return a == X86_64 || a == AArch64
}

// ELFMachine returns the ELF e_machine value expected for binaries that
// run inside a guest of this architecture.
func (a Arch) ELFMachine() elf.Machine {
	if a == AArch64 {
		return elf.EM_AARCH64
	}
	return elf.EM_X86_64
}

// String returns a human-readable architecture name for diagnostics.
func (a Arch) String() string {
	if a == AArch64 {
		return "aarch64"
	}
	return "x86-64"
}

// ESPBootPath returns the UEFI fallback boot path placed on the ESP:
// /EFI/BOOT/BOOTX64.EFI on x86-64, /EFI/BOOT/BOOTAA64.EFI on aarch64.
func (a Arch) ESPBootPath() string {
	if a == AArch64 {
		return "/EFI/BOOT/BOOTAA64.EFI"
	}
	return "/EFI/BOOT/BOOTX64.EFI"
}

// SystemdBootCandidates returns the well-known locations of the
// systemd-boot UEFI binary for this architecture.
func (a Arch) SystemdBootCandidates() []string {
	name := "systemd-bootx64.efi"
	if a == AArch64 {
		name = "systemd-bootaa64.efi"
	}
	return []string{
		"/usr/lib/systemd/boot/efi/" + name,
		"/usr/share/systemd/boot/efi/" + name,
		"/boot/EFI/systemd/" + name,
	}
}

// OVMFCandidates returns the well-known locations of the OVMF/AAVMF
// firmware image for this architecture.
func (a Arch) OVMFCandidates() []string {
	if a == AArch64 {
		return []string{
			"/usr/share/AAVMF/AAVMF_CODE.fd",
			"/usr/share/AAVMF/AAVMF_CODE_4M.fd",
			"/usr/share/OVMF/OVMF_CODE.fd",
			"/usr/share/OVMF/OVMF_CODE_4M.fd",
			"/usr/share/edk2/aarch64/OVMF_CODE.fd",
		}
	}
	return []string{
		"/usr/share/OVMF/OVMF_CODE.fd",
		"/usr/share/OVMF/OVMF_CODE_4M.fd",
		"/usr/share/ovmf/x64/OVMF_CODE.fd",    // Arch Linux (ovmf package)
		"/usr/share/ovmf/x64/OVMF_CODE_4M.fd", // Arch Linux, 4M build
		"/usr/share/edk2/ovmf/OVMF_CODE.fd",   // Arch Linux (legacy edk2-ovmf)
		"/usr/share/ovmf/OVMF.fd",
		"/usr/share/qemu/OVMF.fd",
		"/usr/share/edk2/x64/OVMF_CODE.fd",
	}
}

// KernelCandidates returns the well-known kernel image locations for this
// architecture, given the build host's kernel release (may be empty).
func (a Arch) KernelCandidates(release string) []string {
	var candidates []string
	if release != "" {
		candidates = append(candidates, "/boot/vmlinuz-"+release)
		if a == AArch64 {
			candidates = append(candidates, "/boot/Image-"+release)
		}
	}
	if a == AArch64 {
		return append(candidates, "/boot/Image", "/boot/vmlinuz")
	}
	return append(candidates,
		"/boot/vmlinuz",
		"/boot/vmlinuz-linux",
		"/boot/vmlinuz-linux-lts",
		"/boot/vmlinuz-virt",
	)
}

// Console returns the kernel console device for this architecture under
// QEMU: ttyS0 on x86-64, ttyAMA0 (PL011) on aarch64's virt machine.
func (a Arch) Console() string {
	if a == AArch64 {
		return "ttyAMA0"
	}
	return "ttyS0"
}

// QEMUBinary returns the qemu-system binary name for this architecture.
func (a Arch) QEMUBinary() string {
	if a == AArch64 {
		return "qemu-system-aarch64"
	}
	return "qemu-system-x86_64"
}

// QEMUMachine returns the QEMU machine type for this architecture: q35 on
// x86-64, virt on aarch64.
func (a Arch) QEMUMachine() string {
	if a == AArch64 {
		return "virt"
	}
	return "q35"
}

// CheckBinaryArch verifies that the ELF binary at path was built for the
// target architecture. Guest binaries (dockervm-init, busybox, sshd) must
// match the target arch; a mismatch would produce an image that cannot
// boot, so builds fail loudly instead.
func CheckBinaryArch(path string, a Arch) error {
	f, err := elf.Open(path)
	if err != nil {
		return fmt.Errorf("%s: not a readable ELF binary: %w", path, err)
	}
	defer f.Close()
	if f.Machine != a.ELFMachine() {
		return fmt.Errorf("%s is a %s binary but the target architecture is %s", path, machineName(f.Machine), a)
	}
	return nil
}

// machineName renders an ELF machine type for error messages.
func machineName(m elf.Machine) string {
	switch m {
	case elf.EM_X86_64:
		return "x86-64"
	case elf.EM_AARCH64:
		return "aarch64"
	default:
		return m.String()
	}
}

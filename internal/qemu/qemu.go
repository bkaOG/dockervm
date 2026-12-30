// Package qemu constructs QEMU argument lists for running built VM images,
// both via UEFI firmware and via direct kernel boot, on x86-64 (q35) and
// aarch64 (virt).
package qemu

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/bkaOG/dockervm/internal/arch"
)

// NetSpec describes the VM's network attachment.
type NetSpec struct {
	// Mode is "bridge" (default: tap attached to a LAN bridge via
	// qemu-bridge-helper; the guest gets a real LAN IP via DHCP or a static
	// address) or "none".
	Mode   string
	Bridge string // bridge name for mode "bridge"; default "virbr0"
}

// Spec describes one QEMU invocation.
type Spec struct {
	Binary     string    // defaults to the arch-appropriate qemu-system binary
	Arch       arch.Arch // target arch; empty = x86_64 (legacy default)
	DiskImage  string
	DiskFormat string // raw or qcow2
	// Direct kernel boot (used when Firmware is empty):
	Kernel    string
	Initramfs string
	Cmdline   string
	// UEFI boot (used when Firmware is set): the disk's ESP is booted.
	Firmware string

	MemoryMiB int
	CPUs      int
	KVM       bool
	Net       NetSpec
	ExtraArgs []string
}

// targetArch returns the spec's architecture, defaulting to x86_64 when
// unset so older callers and saved specs keep their historical behavior.
// Callers that read a manifest should pass the manifest's arch explicitly.
func (s Spec) targetArch() arch.Arch {
	if s.Arch.Valid() {
		return s.Arch
	}
	return arch.X86_64
}

// BinaryName returns the QEMU binary name for the target architecture.
func (s Spec) BinaryName() string {
	if s.Binary != "" {
		return s.Binary
	}
	return s.targetArch().QEMUBinary()
}

// Args renders the argument list (without the binary name). It returns an
// error when neither a firmware nor a kernel boot mode is configured,
// instead of emitting an invalid -kernel "" argument.
func (s Spec) Args() ([]string, error) {
	if s.Firmware == "" && s.Kernel == "" {
		return nil, fmt.Errorf("qemu: either Firmware (UEFI boot) or Kernel (direct kernel boot) must be set")
	}
	args := []string{"-machine", s.targetArch().QEMUMachine()}
	if s.KVM {
		args = append(args, "-enable-kvm", "-cpu", "host")
	}
	mem := s.MemoryMiB
	if mem <= 0 {
		mem = 512
	}
	cpus := s.CPUs
	if cpus <= 0 {
		cpus = 1
	}
	args = append(args, "-m", strconv.Itoa(mem), "-smp", strconv.Itoa(cpus))

	format := s.DiskFormat
	if format == "" {
		format = "raw"
	}
	args = append(args, "-drive", fmt.Sprintf("file=%s,format=%s,if=virtio", escapeValue(s.DiskImage), format))

	if s.Firmware != "" {
		args = append(args, "-bios", s.Firmware)
	} else {
		args = append(args, "-kernel", s.Kernel)
		if s.Initramfs != "" {
			args = append(args, "-initrd", s.Initramfs)
		}
		args = append(args, "-append", s.Cmdline)
	}

	if s.Net.Mode != "none" {
		args = append(args, "-netdev", s.netdevArgs(), "-device", "virtio-net-pci,netdev=net0")
	}
	args = append(args, "-nographic", "-no-reboot")
	args = append(args, s.ExtraArgs...)
	return args, nil
}

// netdevArgs renders the -netdev argument value for the configured mode.
func (s Spec) netdevArgs() string {
	br := s.Net.Bridge
	if br == "" {
		br = "virbr0"
	}
	return "bridge,id=net0,br=" + escapeValue(br)
}

// escapeValue escapes a value embedded in a comma-separated QEMU option
// string (e.g. -drive file=..., -netdev br=...): a literal comma is written
// as a doubled comma per QEMU's option parser, so paths and bridge names
// containing commas cannot corrupt or inject options.
func escapeValue(v string) string {
	return strings.ReplaceAll(v, ",", ",,")
}

// CommandLine renders the full command including the binary name, for logs
// and generated job/script files. It returns an error when the spec is
// invalid (see Args).
func (s Spec) CommandLine() (string, error) {
	args, err := s.Args()
	if err != nil {
		return "", err
	}
	quoted := make([]string, 0, len(args)+1)
	quoted = append(quoted, s.BinaryName())
	for _, a := range args {
		if strings.ContainsAny(a, " \t\"'") {
			quoted = append(quoted, fmt.Sprintf("%q", a))
		} else {
			quoted = append(quoted, a)
		}
	}
	return strings.Join(quoted, " "), nil
}

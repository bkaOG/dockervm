// Package qemu constructs qemu-system-x86_64 argument lists for running
// built VM images, both via UEFI firmware and via direct kernel boot.
package qemu

import (
	"fmt"
	"strconv"
	"strings"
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
	Binary     string // defaults to qemu-system-x86_64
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

// BinaryName returns the QEMU binary name.
func (s Spec) BinaryName() string {
	if s.Binary != "" {
		return s.Binary
	}
	return "qemu-system-x86_64"
}

// Args renders the argument list (without the binary name). It returns an
// error when neither a firmware nor a kernel boot mode is configured,
// instead of emitting an invalid -kernel "" argument.
func (s Spec) Args() ([]string, error) {
	if s.Firmware == "" && s.Kernel == "" {
		return nil, fmt.Errorf("qemu: either Firmware (UEFI boot) or Kernel (direct kernel boot) must be set")
	}
	args := []string{"-machine", "q35"}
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
	args = append(args, "-drive", fmt.Sprintf("file=%s,format=%s,if=virtio", s.DiskImage, format))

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
	return "bridge,id=net0,br=" + br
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

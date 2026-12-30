// Package boot locates the boot ingredients (kernel, systemd-boot, OVMF) on
// the build host and renders the systemd-boot configuration placed on the
// EFI System Partition. All discovery is architecture-aware (see
// internal/arch): x86-64 uses BOOTX64.EFI/q35/ttyS0, aarch64 uses
// BOOTAA64.EFI/virt/ttyAMA0.
package boot

import (
	"fmt"
	"os"
	"strings"

	"github.com/bkaOG/dockervm/internal/arch"
)

// ESP target paths inside the EFI System Partition. The bootloader path
// itself is architecture-dependent; use arch.Arch.ESPBootPath.
const (
	ESPKernel     = "/vmlinuz"
	ESPInitramfs  = "/initramfs.img"
	ESPLoaderConf = "/loader/loader.conf"
	ESPEntryConf  = "/loader/entries/dockervm.conf"
)

func firstExisting(candidates []string) string {
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && st.Mode().IsRegular() {
			return c
		}
	}
	return ""
}

func requireExplicit(explicit, what string) (string, error) {
	if st, err := os.Stat(explicit); err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("%s not found at %s", what, explicit)
	}
	return explicit, nil
}

// FindKernel locates a kernel image for the target architecture. An
// explicit path wins; otherwise well-known locations are searched. The
// kernel must have virtio and ext4 built in (or be paired with an initramfs
// providing them). On aarch64, direct kernel boot expects an uncompressed
// Image (or one QEMU accepts).
func FindKernel(explicit string, a arch.Arch) (string, error) {
	if explicit != "" {
		return requireExplicit(explicit, "kernel")
	}
	release := ""
	if data, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		release = strings.TrimSpace(string(data))
	}
	candidates := a.KernelCandidates(release)
	if k := firstExisting(candidates); k != "" {
		return k, nil
	}
	return "", fmt.Errorf("no %s kernel found in %s; pass --kernel explicitly", a, strings.Join(candidates, ", "))
}

// FindSystemdBoot locates the systemd-boot UEFI binary for the target
// architecture.
func FindSystemdBoot(explicit string, a arch.Arch) (string, error) {
	if explicit != "" {
		return requireExplicit(explicit, "systemd-boot")
	}
	candidates := a.SystemdBootCandidates()
	if b := firstExisting(candidates); b != "" {
		return b, nil
	}
	return "", fmt.Errorf("systemd-boot for %s not found in %s (install the systemd-boot package) or pass --systemd-boot explicitly", a, strings.Join(candidates, ", "))
}

// FindOVMF locates an OVMF/AAVMF firmware image for the target architecture.
func FindOVMF(explicit string, a arch.Arch) (string, error) {
	if explicit != "" {
		return requireExplicit(explicit, "OVMF firmware")
	}
	candidates := a.OVMFCandidates()
	if f := firstExisting(candidates); f != "" {
		return f, nil
	}
	return "", fmt.Errorf("OVMF firmware for %s not found in %s; pass --firmware explicitly", a, strings.Join(candidates, ", "))
}

// KernelCmdline builds the kernel command line. The root filesystem is
// addressed by PARTUUID so the image boots regardless of the storage
// controller (virtio-blk, virtio-scsi, AHCI) chosen by the hypervisor. The
// console device is architecture-specific (ttyS0 on x86-64, ttyAMA0 on
// aarch64).
func KernelCmdline(rootPARTUUID string, extra []string, a arch.Arch) string {
	parts := []string{
		"root=PARTUUID=" + rootPARTUUID,
		"rootfstype=ext4",
		"rw",
		"rootwait",
		"init=" + "/dockervm-init",
		"console=" + a.Console(),
	}
	parts = append(parts, extra...)
	return strings.Join(parts, " ")
}

// LoaderConf renders loader/loader.conf.
func LoaderConf() string {
	return "default dockervm\ntimeout 0\neditor no\n"
}

// EntryConf renders loader/entries/dockervm.conf. initramfs may be empty.
func EntryConf(cmdline, initramfsTarget string) string {
	var b strings.Builder
	b.WriteString("title Dockervm\n")
	b.WriteString("linux " + ESPKernel + "\n")
	if initramfsTarget != "" {
		b.WriteString("initrd " + initramfsTarget + "\n")
	}
	b.WriteString("options " + cmdline + "\n")
	return b.String()
}

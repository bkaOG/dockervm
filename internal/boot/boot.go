// Package boot locates the boot ingredients (kernel, systemd-boot, OVMF) on
// the build host and renders the systemd-boot configuration placed on the
// EFI System Partition.
package boot

import (
	"fmt"
	"os"
	"strings"
)

// ESP target paths inside the EFI System Partition.
const (
	ESPBootX64    = "/EFI/BOOT/BOOTX64.EFI"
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

// FindKernel locates a kernel image. An explicit path wins; otherwise
// well-known locations are searched. The kernel must have virtio and ext4
// built in (or be paired with an initramfs providing them).
func FindKernel(explicit string) (string, error) {
	if explicit != "" {
		return requireExplicit(explicit, "kernel")
	}
	release := ""
	if data, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		release = strings.TrimSpace(string(data))
	}
	candidates := []string{}
	if release != "" {
		candidates = append(candidates, "/boot/vmlinuz-"+release)
	}
	candidates = append(candidates,
		"/boot/vmlinuz",
		"/boot/vmlinuz-linux",
		"/boot/vmlinuz-linux-lts",
		"/boot/vmlinuz-virt",
	)
	if k := firstExisting(candidates); k != "" {
		return k, nil
	}
	return "", fmt.Errorf("no kernel found in %s; pass --kernel explicitly", strings.Join(candidates, ", "))
}

// FindSystemdBoot locates the systemd-boot UEFI binary.
func FindSystemdBoot(explicit string) (string, error) {
	if explicit != "" {
		return requireExplicit(explicit, "systemd-boot")
	}
	candidates := []string{
		"/usr/lib/systemd/boot/efi/systemd-bootx64.efi",
		"/usr/share/systemd/boot/efi/systemd-bootx64.efi",
		"/usr/lib/systemd/boot/efi/systemd-bootx64.efi",
		"/boot/EFI/systemd/systemd-bootx64.efi",
	}
	if b := firstExisting(candidates); b != "" {
		return b, nil
	}
	return "", fmt.Errorf("systemd-bootx64.efi not found (install the systemd-boot package) or pass --systemd-boot explicitly")
}

// FindOVMF locates an OVMF firmware image for UEFI boots.
func FindOVMF(explicit string) (string, error) {
	if explicit != "" {
		return requireExplicit(explicit, "OVMF firmware")
	}
	candidates := []string{
		"/usr/share/OVMF/OVMF_CODE.fd",
		"/usr/share/OVMF/OVMF_CODE_4M.fd",
		"/usr/share/ovmf/OVMF.fd",
		"/usr/share/qemu/OVMF.fd",
		"/usr/share/edk2/x64/OVMF_CODE.fd",
	}
	if f := firstExisting(candidates); f != "" {
		return f, nil
	}
	return "", fmt.Errorf("OVMF firmware not found in %s; pass --firmware explicitly", strings.Join(candidates, ", "))
}

// KernelCmdline builds the kernel command line. The root filesystem is
// addressed by PARTUUID so the image boots regardless of the storage
// controller (virtio-blk, virtio-scsi, AHCI) chosen by the hypervisor.
func KernelCmdline(rootPARTUUID string, extra []string) string {
	parts := []string{
		"root=PARTUUID=" + rootPARTUUID,
		"rootfstype=ext4",
		"rw",
		"rootwait",
		"init=" + "/dockervm-init",
		"console=ttyS0",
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

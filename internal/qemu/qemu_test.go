package qemu

import (
	"strings"
	"testing"
)

func TestArgsDirectKernelBoot(t *testing.T) {
	s := Spec{
		DiskImage:  "/out/disk.img",
		DiskFormat: "raw",
		Kernel:     "/out/vmlinuz",
		Cmdline:    "root=PARTUUID=x rw init=/dockervm-init",
		MemoryMiB:  256,
		CPUs:       2,
		KVM:        true,
		Net:        true,
	}
	args := strings.Join(s.Args(), " ")
	for _, want := range []string{
		"-machine q35",
		"-enable-kvm -cpu host",
		"-m 256 -smp 2",
		"-drive file=/out/disk.img,format=raw,if=virtio",
		"-kernel /out/vmlinuz",
		"-append root=PARTUUID=x rw init=/dockervm-init",
		"-netdev user,id=net0 -device virtio-net-pci,netdev=net0",
		"-nographic -no-reboot",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("args missing %q:\n%s", want, args)
		}
	}
	if strings.Contains(args, "-bios") {
		t.Errorf("direct boot must not pass -bios:\n%s", args)
	}
}

func TestArgsFirmwareBoot(t *testing.T) {
	s := Spec{
		DiskImage:  "/out/disk.qcow2",
		DiskFormat: "qcow2",
		Firmware:   "/usr/share/OVMF/OVMF_CODE.fd",
		MemoryMiB:  512,
		CPUs:       1,
	}
	args := strings.Join(s.Args(), " ")
	for _, want := range []string{
		"-drive file=/out/disk.qcow2,format=qcow2,if=virtio",
		"-bios /usr/share/OVMF/OVMF_CODE.fd",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("args missing %q:\n%s", want, args)
		}
	}
	for _, unwanted := range []string{"-kernel", "-append", "-enable-kvm", "-netdev"} {
		if strings.Contains(args, unwanted) {
			t.Errorf("firmware boot args should not contain %q:\n%s", unwanted, args)
		}
	}
}

func TestArgsDefaults(t *testing.T) {
	s := Spec{DiskImage: "d.img", Kernel: "k", Cmdline: "c"}
	args := strings.Join(s.Args(), " ")
	if !strings.Contains(args, "-m 512 -smp 1") {
		t.Errorf("default memory/cpus not applied:\n%s", args)
	}
	if !strings.Contains(args, "format=raw") {
		t.Errorf("default format not applied:\n%s", args)
	}
	if s.BinaryName() != "qemu-system-x86_64" {
		t.Errorf("BinaryName = %q", s.BinaryName())
	}
}

func TestArgsInitramfs(t *testing.T) {
	s := Spec{DiskImage: "d.img", Kernel: "k", Initramfs: "i.img", Cmdline: "c"}
	args := strings.Join(s.Args(), " ")
	if !strings.Contains(args, "-initrd i.img") {
		t.Errorf("missing -initrd:\n%s", args)
	}
}

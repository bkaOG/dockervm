package qemu

import (
	"strings"
	"testing"
)

// mustArgs renders args or fails the test.
func mustArgs(t *testing.T, s Spec) []string {
	t.Helper()
	args, err := s.Args()
	if err != nil {
		t.Fatalf("Args: %v", err)
	}
	return args
}

func joinArgs(t *testing.T, s Spec) string {
	t.Helper()
	return strings.Join(mustArgs(t, s), " ")
}

func TestArgsDirectKernelBoot(t *testing.T) {
	s := Spec{
		DiskImage:  "/out/disk.img",
		DiskFormat: "raw",
		Kernel:     "/out/vmlinuz",
		Cmdline:    "root=PARTUUID=x rw init=/dockervm-init",
		MemoryMiB:  256,
		CPUs:       2,
		KVM:        true,
		Net:        NetSpec{Mode: "bridge", Bridge: "br0"},
	}
	args := joinArgs(t, s)
	for _, want := range []string{
		"-machine q35",
		"-enable-kvm -cpu host",
		"-m 256 -smp 2",
		"-drive file=/out/disk.img,format=raw,if=virtio",
		"-kernel /out/vmlinuz",
		"-append root=PARTUUID=x rw init=/dockervm-init",
		"-netdev bridge,id=net0,br=br0 -device virtio-net-pci,netdev=net0",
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
		Net:        NetSpec{Mode: "bridge"},
	}
	args := joinArgs(t, s)
	for _, want := range []string{
		"-drive file=/out/disk.qcow2,format=qcow2,if=virtio",
		"-bios /usr/share/OVMF/OVMF_CODE.fd",
		"-netdev bridge,id=net0,br=virbr0", // default bridge name
	} {
		if !strings.Contains(args, want) {
			t.Errorf("args missing %q:\n%s", want, args)
		}
	}
	for _, unwanted := range []string{"-kernel", "-append", "-enable-kvm"} {
		if strings.Contains(args, unwanted) {
			t.Errorf("firmware boot args should not contain %q:\n%s", unwanted, args)
		}
	}
}

func TestArgsNetNone(t *testing.T) {
	s := Spec{DiskImage: "d.img", Kernel: "k", Cmdline: "c", Net: NetSpec{Mode: "none"}}
	args := joinArgs(t, s)
	if strings.Contains(args, "-netdev") || strings.Contains(args, "virtio-net") {
		t.Errorf("net=none must not attach a NIC:\n%s", args)
	}
}

func TestArgsDefaults(t *testing.T) {
	s := Spec{DiskImage: "d.img", Kernel: "k", Cmdline: "c"}
	args := joinArgs(t, s)
	if !strings.Contains(args, "-m 512 -smp 1") {
		t.Errorf("default memory/cpus not applied:\n%s", args)
	}
	if !strings.Contains(args, "format=raw") {
		t.Errorf("default format not applied:\n%s", args)
	}
	// Empty net mode defaults to bridge with the default bridge name.
	if !strings.Contains(args, "-netdev bridge,id=net0,br=virbr0") {
		t.Errorf("default bridge networking not applied:\n%s", args)
	}
	if s.BinaryName() != "qemu-system-x86_64" {
		t.Errorf("BinaryName = %q", s.BinaryName())
	}
}

func TestArgsInitramfs(t *testing.T) {
	s := Spec{DiskImage: "d.img", Kernel: "k", Initramfs: "i.img", Cmdline: "c"}
	args := joinArgs(t, s)
	if !strings.Contains(args, "-initrd i.img") {
		t.Errorf("missing -initrd:\n%s", args)
	}
}

func TestArgsNoBootMode(t *testing.T) {
	// Neither firmware nor kernel configured: must error instead of
	// emitting a silent -kernel "".
	s := Spec{DiskImage: "d.img"}
	if _, err := s.Args(); err == nil {
		t.Error("expected error when neither Firmware nor Kernel is set")
	}
	if _, err := s.CommandLine(); err == nil {
		t.Error("expected CommandLine error when neither Firmware nor Kernel is set")
	}
}

func TestArgsAArch64(t *testing.T) {
	s := Spec{
		Arch:      "aarch64",
		DiskImage: "/out/disk.img",
		Kernel:    "/out/Image",
		Cmdline:   "root=PARTUUID=x rw console=ttyAMA0",
		Net:       NetSpec{Mode: "bridge", Bridge: "br0"},
	}
	args := joinArgs(t, s)
	for _, want := range []string{
		"-machine virt",
		"-drive file=/out/disk.img,format=raw,if=virtio",
		"-kernel /out/Image",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("aarch64 args missing %q:\n%s", want, args)
		}
	}
	if strings.Contains(args, "q35") {
		t.Errorf("aarch64 args must not use the x86 q35 machine:\n%s", args)
	}
	if s.BinaryName() != "qemu-system-aarch64" {
		t.Errorf("BinaryName = %q, want qemu-system-aarch64", s.BinaryName())
	}
}

func TestArgsCommaEscaping(t *testing.T) {
	// QEMU option values are comma-separated; literal commas must be
	// doubled so paths/bridge names cannot corrupt or inject options.
	s := Spec{
		DiskImage: "/out/my,disk.img",
		Kernel:    "k",
		Cmdline:   "c",
		Net:       NetSpec{Mode: "bridge", Bridge: "br,0"},
	}
	args := joinArgs(t, s)
	if !strings.Contains(args, "file=/out/my,,disk.img,format=raw") {
		t.Errorf("disk path comma not escaped:\n%s", args)
	}
	if !strings.Contains(args, "br=br,,0") {
		t.Errorf("bridge name comma not escaped:\n%s", args)
	}
}

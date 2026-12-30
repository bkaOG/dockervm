package nomad

import (
	"strings"
	"testing"

	"github.com/bkaOG/dockervm/internal/qemu"
)

func TestJobHCLFirmwareBoot(t *testing.T) {
	hcl, err := JobHCL(Spec{
		JobName:     "dockervm-nginx",
		Datacenters: []string{"dc1", "dc2"},
		ArtifactURL: "https://example.com/images/disk.img",
		DiskFormat:  "raw",
		Firmware:    "/usr/share/OVMF/OVMF_CODE.fd",
		MemoryMiB:   512,
		CPUs:        2,
		KVM:         true,
	})
	if err != nil {
		t.Fatalf("JobHCL: %v", err)
	}
	for _, want := range []string{
		`job "dockervm-nginx"`,
		`datacenters = ["dc1", "dc2"]`,
		`driver = "raw_exec"`,
		`source      = "https://example.com/images/disk.img"`,
		`command = "qemu-system-x86_64"`,
		`"-drive", "file=local/disk.img,format=raw,if=virtio"`,
		`"-bios", "/usr/share/OVMF/OVMF_CODE.fd"`,
		`"-netdev", "bridge,id=net0,br=virbr0"`,
		"cpu    = 200",
		"memory = 512",
		"-enable-kvm",
	} {
		if !strings.Contains(hcl, want) {
			t.Errorf("job HCL missing %q:\n%s", want, hcl)
		}
	}
	if strings.Contains(hcl, `"-kernel"`) {
		t.Errorf("firmware boot should not have -kernel:\n%s", hcl)
	}
}

func TestJobHCLDirectKernelBoot(t *testing.T) {
	hcl, err := JobHCL(Spec{
		JobName:      "vm",
		ArtifactURL:  "https://example.com/disk.qcow2",
		DiskFileName: "disk.qcow2",
		DiskFormat:   "qcow2",
		KernelURL:    "https://example.com/vmlinuz",
		InitramfsURL: "https://example.com/initramfs.img",
		Cmdline:      "root=PARTUUID=x rw init=/dockervm-init console=ttyS0",
		CmdlineExtra: []string{"dockervm.net=static", "dockervm.ip=10.0.0.5/24", "dockervm.gw=10.0.0.1"},
		Net:          qemu.NetSpec{Mode: "bridge", Bridge: "br0"},
	})
	if err != nil {
		t.Fatalf("JobHCL: %v", err)
	}
	for _, want := range []string{
		`source      = "https://example.com/vmlinuz"`,
		`source      = "https://example.com/initramfs.img"`,
		`"-kernel", "local/vmlinuz"`,
		`"-initrd", "local/initramfs.img"`,
		`"-append", "root=PARTUUID=x rw init=/dockervm-init console=ttyS0 dockervm.net=static dockervm.ip=10.0.0.5/24 dockervm.gw=10.0.0.1"`,
		"format=qcow2",
		`"-netdev", "bridge,id=net0,br=br0"`,
	} {
		if !strings.Contains(hcl, want) {
			t.Errorf("job HCL missing %q:\n%s", want, hcl)
		}
	}
	if strings.Contains(hcl, `"-bios"`) {
		t.Errorf("direct kernel boot should not have -bios:\n%s", hcl)
	}
}

func TestJobHCLErrors(t *testing.T) {
	if _, err := JobHCL(Spec{JobName: "x"}); err == nil {
		t.Error("expected error without ArtifactURL")
	}
	if _, err := JobHCL(Spec{ArtifactURL: "https://x"}); err == nil {
		t.Error("expected error without JobName")
	}
}

func TestJobHCLArtifactDestinations(t *testing.T) {
	// Artifact destinations pin downloaded file names to the QEMU argument
	// paths, regardless of the URL basename.
	hcl, err := JobHCL(Spec{
		JobName:        "vm",
		ArtifactURL:    "https://cdn.example.com/signed/url?token=abc", // basename ≠ file name
		DiskFileName:   "disk.qcow2",
		DiskFormat:     "qcow2",
		KernelURL:      "https://cdn.example.com/k/abc123",
		KernelFileName: "vmlinuz",
		InitramfsURL:   "https://cdn.example.com/i/xyz",
		InitramfsName:  "initramfs.img",
		Cmdline:        "root=PARTUUID=x rw",
		Firmware:       "/ovmf.fd",
	})
	if err != nil {
		t.Fatalf("JobHCL: %v", err)
	}
	for _, want := range []string{
		`source      = "https://cdn.example.com/signed/url?token=abc"`,
		`mode        = "file"`,
		`destination = "local/disk.qcow2"`,
		`destination = "local/vmlinuz"`,
		`destination = "local/initramfs.img"`,
		"file=local/disk.qcow2,format=qcow2",
		"# Boot mode: by default the all-in-one disk image is booted via OVMF",
	} {
		if !strings.Contains(hcl, want) {
			t.Errorf("job HCL missing %q:\n%s", want, hcl)
		}
	}
}

func TestJobHCLArtifactChecksum(t *testing.T) {
	withChecksum, err := JobHCL(Spec{
		JobName:          "vm",
		ArtifactURL:      "https://x/disk.img",
		ArtifactChecksum: "sha256:abc123",
		Firmware:         "/ovmf.fd",
	})
	if err != nil {
		t.Fatalf("JobHCL: %v", err)
	}
	if !strings.Contains(withChecksum, `checksum = "sha256:abc123"`) {
		t.Errorf("checksum missing:\n%s", withChecksum)
	}

	without, err := JobHCL(Spec{
		JobName:     "vm",
		ArtifactURL: "https://x/disk.img",
		Firmware:    "/ovmf.fd",
	})
	if err != nil {
		t.Fatalf("JobHCL: %v", err)
	}
	if strings.Contains(without, "checksum") {
		t.Errorf("checksum block should be omitted when unset:\n%s", without)
	}
}

func TestJobHCLDefaults(t *testing.T) {
	hcl, err := JobHCL(Spec{
		JobName:     "vm",
		ArtifactURL: "https://example.com/disk.img",
		Firmware:    "/ovmf.fd",
	})
	if err != nil {
		t.Fatalf("JobHCL: %v", err)
	}
	if !strings.Contains(hcl, `datacenters = ["dc1"]`) {
		t.Errorf("default datacenter missing:\n%s", hcl)
	}
	if !strings.Contains(hcl, "memory = 512") {
		t.Errorf("default memory missing:\n%s", hcl)
	}
}

func TestJobHCLJobType(t *testing.T) {
	base := Spec{
		JobName:     "dockervm-app",
		ArtifactURL: "https://example.com/disk.img",
		Firmware:    "/usr/share/OVMF/OVMF_CODE.fd",
	}
	// Empty JobType keeps the historical service default.
	hcl, err := JobHCL(base)
	if err != nil {
		t.Fatalf("JobHCL: %v", err)
	}
	if !strings.Contains(hcl, `type        = "service"`) {
		t.Errorf("default job type should be service:\n%s", hcl)
	}
	// Batch jobs (one-shot workloads) render type = "batch".
	batch := base
	batch.JobType = "batch"
	hcl, err = JobHCL(batch)
	if err != nil {
		t.Fatalf("JobHCL batch: %v", err)
	}
	if !strings.Contains(hcl, `type        = "batch"`) {
		t.Errorf("batch job type not rendered:\n%s", hcl)
	}
	if !strings.Contains(hcl, "# Job type: batch") {
		t.Errorf("job type comment missing:\n%s", hcl)
	}
	// Invalid job types are rejected.
	bad := base
	bad.JobType = "system"
	if _, err := JobHCL(bad); err == nil {
		t.Error("expected error for invalid JobType")
	}
}

func TestJobHCLArch(t *testing.T) {
	hcl, err := JobHCL(Spec{
		JobName:     "dockervm-arm",
		Arch:        "aarch64",
		ArtifactURL: "https://example.com/disk.img",
		Firmware:    "/usr/share/AAVMF/AAVMF_CODE.fd",
	})
	if err != nil {
		t.Fatalf("JobHCL: %v", err)
	}
	for _, want := range []string{
		`command = "qemu-system-aarch64"`,
		`"-machine", "virt"`,
		"# Architecture: aarch64",
	} {
		if !strings.Contains(hcl, want) {
			t.Errorf("aarch64 job HCL missing %q:\n%s", want, hcl)
		}
	}
}

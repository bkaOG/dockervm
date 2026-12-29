package proxmox

import (
	"strings"
	"testing"
)

func TestImportScript(t *testing.T) {
	script, err := ImportScript(Spec{
		VMID:      100,
		Name:      "dockervm-nginx",
		Storage:   "local-lvm",
		ImagePath: "/root/disk.qcow2",
		MemoryMiB: 1024,
		CPUs:      2,
		Bridge:    "vmbr1",
		Start:     true,
	})
	if err != nil {
		t.Fatalf("ImportScript: %v", err)
	}
	for _, want := range []string{
		"#!/usr/bin/env bash",
		"set -euo pipefail",
		"VMID=100",
		`NAME="dockervm-nginx"`,
		`IMAGE="/root/disk.qcow2"`,
		"MEMORY=1024",
		"CORES=2",
		`BRIDGE="vmbr1"`,
		"qm create",
		"--bios ovmf",
		"--machine q35",
		"--scsihw virtio-scsi-single",
		"qm importdisk",
		"--scsi0",
		"--efidisk0",
		"--boot order=scsi0",
		`qm start "$VMID"`,
		"refusing to overwrite",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script missing %q:\n%s", want, script)
		}
	}
}

func TestImportScriptNoStart(t *testing.T) {
	script, err := ImportScript(Spec{
		VMID:      101,
		Name:      "vm",
		ImagePath: "disk.img",
		Start:     false,
	})
	if err != nil {
		t.Fatalf("ImportScript: %v", err)
	}
	if strings.Contains(script, "\nqm start") {
		t.Errorf("script should not start the VM when Start=false:\n%s", script)
	}
	if !strings.Contains(script, "# qm start") {
		t.Errorf("script should contain a commented-out qm start:\n%s", script)
	}
}

func TestImportScriptDefaults(t *testing.T) {
	script, err := ImportScript(Spec{VMID: 102, Name: "vm", ImagePath: "disk.img"})
	if err != nil {
		t.Fatalf("ImportScript: %v", err)
	}
	for _, want := range []string{`STORAGE="local-lvm"`, "MEMORY=512", "CORES=1", `BRIDGE="vmbr0"`} {
		if !strings.Contains(script, want) {
			t.Errorf("default missing %q:\n%s", want, script)
		}
	}
}

func TestImportScriptErrors(t *testing.T) {
	if _, err := ImportScript(Spec{Name: "vm", ImagePath: "x"}); err == nil {
		t.Error("expected error for missing VMID")
	}
	if _, err := ImportScript(Spec{VMID: 1, ImagePath: "x"}); err == nil {
		t.Error("expected error for missing Name")
	}
	if _, err := ImportScript(Spec{VMID: 1, Name: "vm"}); err == nil {
		t.Error("expected error for missing ImagePath")
	}
}

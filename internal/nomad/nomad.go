// Package nomad generates Nomad job specifications that run a built VM image
// under QEMU using Nomad's built-in raw_exec driver.
package nomad

import (
	"fmt"
	"strconv"
	"strings"
	"text/template"

	"github.com/bkaOG/dockervm/internal/arch"
	"github.com/bkaOG/dockervm/internal/qemu"
)

// Spec describes the job to generate.
type Spec struct {
	JobName     string
	Datacenters []string

	// JobType is "service" or "batch" (empty = "service", the historical
	// default). The CLI derives it from the image's restart policy:
	// "always" → service (Nomad restarts crashed VMs), "on-failure"/"no" →
	// batch (a clean guest poweroff marks the job completed instead of
	// rerunning a finished one-shot workload).
	JobType string
	// Arch is the image's target architecture; it selects the QEMU binary
	// and machine type. Empty = x86_64 (legacy images).
	Arch arch.Arch

	// ArtifactURL is the HTTP(S) URL the Nomad client downloads the disk
	// image from (artifact stanza).
	ArtifactURL  string
	DiskFileName string // file name inside the task dir, e.g. disk.img
	DiskFormat   string // raw or qcow2
	// ArtifactChecksum is an optional Nomad artifact checksum for the disk
	// image, e.g. "md5:..." or "sha256:...".
	ArtifactChecksum string

	// Optional direct-kernel-boot artifacts. When KernelURL is set the job
	// boots via -kernel/-append instead of OVMF.
	KernelURL      string
	KernelFileName string
	InitramfsURL   string
	InitramfsName  string
	Cmdline        string

	// Firmware is the OVMF path on the Nomad client, used when KernelURL is
	// empty.
	Firmware string

	// Net is the VM network attachment: bridge (default, real LAN IP on the
	// client's network) or none.
	Net qemu.NetSpec
	// CmdlineExtra holds extra kernel parameters for direct kernel boot,
	// e.g. static IP overrides (dockervm.ip=...). Only applied when
	// KernelURL is set; UEFI boots use the baked-in image config.
	CmdlineExtra []string

	MemoryMiB int
	CPUs      int
	KVM       bool
}

const jobTemplate = `job "{{.JobName}}" {
  datacenters = [{{range $i, $dc := .Datacenters}}{{if $i}}, {{end}}"{{$dc}}"{{end}}]
  type        = "{{.JobType}}"

  group "vm" {
    count = 1

    task "vm" {
      driver = "raw_exec"

      artifact {
        source      = "{{.ArtifactURL}}"
        mode        = "file"
        destination = "local/{{.DiskFileName}}"
{{- if .ArtifactChecksum}}
        options {
          checksum = "{{.ArtifactChecksum}}"
        }
{{- end}}
      }
{{- if .KernelURL}}
      artifact {
        source      = "{{.KernelURL}}"
        mode        = "file"
        destination = "local/{{.KernelFileName}}"
      }
{{- end}}
{{- if .InitramfsURL}}
      artifact {
        source      = "{{.InitramfsURL}}"
        mode        = "file"
        destination = "local/{{.InitramfsName}}"
      }
{{- end}}

      config {
        command = "{{.Binary}}"
        args    = [{{range $i, $a := .Args}}{{if $i}}, {{end}}{{$a | printf "%q"}}{{end}}]
      }

      resources {
        cpu    = {{.CPU}}
        memory = {{.MemoryMiB}}
      }
    }
  }
}
`

func escapeAll(values []string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = escapeHCL(v)
	}
	return out
}

// escapeHCL escapes a string for interpolation into a double-quoted HCL
// string, so user-provided values (job names, URLs) cannot break the
// generated job file.
func escapeHCL(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return s
}

// JobHCL renders the Nomad job specification.
func JobHCL(s Spec) (string, error) {
	if s.ArtifactURL == "" {
		return "", fmt.Errorf("ArtifactURL is required")
	}
	if s.JobName == "" {
		return "", fmt.Errorf("JobName is required")
	}
	if s.JobType == "" {
		s.JobType = "service"
	}
	if s.JobType != "service" && s.JobType != "batch" {
		return "", fmt.Errorf("invalid JobType %q (want service or batch)", s.JobType)
	}
	if !s.Arch.Valid() {
		s.Arch = arch.X86_64 // legacy manifests without an arch field
	}
	if len(s.Datacenters) == 0 {
		s.Datacenters = []string{"dc1"}
	}
	if s.DiskFileName == "" {
		s.DiskFileName = "disk.img"
	}
	if s.KernelFileName == "" {
		s.KernelFileName = "vmlinuz"
	}
	if s.InitramfsName == "" {
		s.InitramfsName = "initramfs.img"
	}

	// Artifact paths are relative to the task working directory (the cwd of
	// raw_exec tasks). Artifact destinations use mode="file" with the same
	// relative paths, so downloads always land exactly where QEMU expects
	// them, regardless of URL basenames. This deliberately avoids
	// ${NOMAD_TASK_DIR}, whose meaning differs across task drivers.
	qs := qemu.Spec{
		Arch:       s.Arch,
		DiskImage:  "local/" + s.DiskFileName,
		DiskFormat: s.DiskFormat,
		MemoryMiB:  s.MemoryMiB,
		CPUs:       s.CPUs,
		KVM:        s.KVM,
		Net:        s.Net,
	}
	if s.KernelURL != "" {
		qs.Kernel = "local/" + s.KernelFileName
		qs.Cmdline = strings.Join(append([]string{s.Cmdline}, s.CmdlineExtra...), " ")
		if s.InitramfsURL != "" {
			qs.Initramfs = "local/" + s.InitramfsName
		}
	} else {
		qs.Firmware = s.Firmware
	}

	cpu := s.CPUs * 100
	if cpu <= 0 {
		cpu = 100
	}
	mem := s.MemoryMiB
	if mem <= 0 {
		mem = 512
	}

	args, err := qs.Args()
	if err != nil {
		return "", err
	}
	tmpl, err := template.New("job").Parse(jobTemplate)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# Generated by dockervm. Requires raw_exec enabled on Nomad clients:\n")
	b.WriteString("#   driver.raw_exec.enabled = true\n")
	b.WriteString("# Boot mode: by default the all-in-one disk image is booted via OVMF\n")
	b.WriteString("# (kernel + bootloader live in the image's EFI system partition), so only\n")
	b.WriteString("# the disk artifact is needed. Artifacts use mode=\"file\" with destinations\n")
	b.WriteString("# under local/ (relative to the task working directory, which is the cwd of\n")
	b.WriteString("# raw_exec tasks); QEMU references the same relative paths, so downloads\n")
	b.WriteString("# always land where QEMU expects them regardless of URL basenames.\n")
	b.WriteString("# Networking: bridge mode attaches the VM to a LAN bridge on the client\n")
	b.WriteString("# (qemu-bridge-helper must be permitted to add tap devices); the guest\n")
	b.WriteString("# configures its LAN IP via DHCP (or a static address baked into the image).\n")
	fmt.Fprintf(&b, "# Job type: %s (derived from the image's restart policy: 'always' → service,\n", s.JobType)
	b.WriteString("# 'on-failure'/'no' → batch so a clean guest poweroff completes the job\n")
	b.WriteString("# instead of rerunning a finished workload).\n")
	fmt.Fprintf(&b, "# Architecture: %s (Nomad clients must match the image architecture).\n", string(s.Arch))
	if err := tmpl.Execute(&b, map[string]any{
		"JobName":          escapeHCL(s.JobName),
		"JobType":          s.JobType,
		"Datacenters":      escapeAll(s.Datacenters),
		"ArtifactURL":      escapeHCL(s.ArtifactURL),
		"KernelURL":        escapeHCL(s.KernelURL),
		"InitramfsURL":     escapeHCL(s.InitramfsURL),
		"DiskFileName":     escapeHCL(s.DiskFileName),
		"KernelFileName":   escapeHCL(s.KernelFileName),
		"InitramfsName":    escapeHCL(s.InitramfsName),
		"ArtifactChecksum": escapeHCL(s.ArtifactChecksum),
		"Binary":           qs.BinaryName(),
		"Args":             args,
		"CPU":              strconv.Itoa(cpu),
		"MemoryMiB":        mem,
	}); err != nil {
		return "", err
	}
	return b.String(), nil
}

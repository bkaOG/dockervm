// Package manifest defines build-manifest.json, the metadata file written
// next to every built VM image and consumed by the run/nomad generators.
package manifest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// FileName is the manifest file name inside an output directory.
const FileName = "build-manifest.json"

// Version is the manifest schema version.
const Version = 1

// Port is a single exposed port captured from the image config.
type Port struct {
	Number int    `json:"number"`
	Proto  string `json:"proto"` // tcp or udp
}

// Manifest describes one built VM image.
type Manifest struct {
	Version            int               `json:"version"`
	CreatedAt          time.Time         `json:"createdAt"`
	SourceImage        string            `json:"sourceImage"`
	Arch               string            `json:"arch,omitempty"` // x86_64 or aarch64; empty = legacy x86_64
	DiskSizeBytes      int64             `json:"diskSizeBytes"`
	ESPBytes           int64             `json:"espBytes"`
	Formats            []string          `json:"formats"`
	Files              map[string]string `json:"files"`
	RootPARTUUID       string            `json:"rootPARTUUID"`
	KernelCmdline      string            `json:"kernelCmdline"`
	OwnershipPreserved bool              `json:"ownershipPreserved"`
	Warnings           []string          `json:"warnings,omitempty"`

	// Runtime behavior baked into the image:
	Ports            []Port `json:"ports,omitempty"`
	NetworkMode      string `json:"networkMode,omitempty"`
	Hostname         string `json:"hostname,omitempty"`
	RestartPolicy    string `json:"restartPolicy,omitempty"`
	BusyboxIncluded  bool   `json:"busyboxIncluded"`
	SSHEnabled       bool   `json:"sshEnabled"`
	SSHPort          int    `json:"sshPort,omitempty"`
	SSHPasswordAuth  bool   `json:"sshPasswordAuth"`
	SSHServerVersion string `json:"sshServerVersion,omitempty"`
	RootPasswordSet  bool   `json:"rootPasswordSet"`
}

// Save writes the manifest into dir.
func Save(dir string, m *Manifest) error {
	m.Version = Version
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, FileName), append(data, '\n'), 0o644)
}

// Load reads the manifest from dir.
func Load(dir string) (*Manifest, error) {
	path := filepath.Join(dir, FileName)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w (run `dockervm build` first?)", err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if m.Version != Version {
		return nil, fmt.Errorf("%s: unsupported manifest version %d", path, m.Version)
	}
	return &m, nil
}

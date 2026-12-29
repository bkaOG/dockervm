// Package config defines the dockervm YAML configuration file. Config values
// become the defaults for the corresponding command flags; explicitly passed
// command-line flags always win over the config file.
//
// Discovery: an explicit --config <path> flag wins; otherwise dockervm.yaml
// or dockervm.yml in the current directory is used when present.
package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// FileName candidates searched in the current directory when --config is
// not given.
var discoverNames = []string{"dockervm.yaml", "dockervm.yml"}

// File is the root of the YAML configuration file. Every section is
// optional. Scalar pointers are nil when unset, so built-in defaults apply;
// explicit zero/false values in the file are respected.
type File struct {
	Build   BuildSection   `yaml:"build"`
	Run     RunSection     `yaml:"run"`
	Nomad   NomadSection   `yaml:"nomad"`
	Proxmox ProxmoxSection `yaml:"proxmox"`
}

type BuildSection struct {
	Image       string `yaml:"image"`
	Dockerfile  string `yaml:"dockerfile"`
	Context     string `yaml:"context"`
	Tag         string `yaml:"tag"`
	Output      string `yaml:"output"`
	DiskSize    string `yaml:"diskSize"`
	ESPSize     string `yaml:"espSize"`
	Format      string `yaml:"format"`
	Kernel      string `yaml:"kernel"`
	Initramfs   string `yaml:"initramfs"`
	SystemdBoot string `yaml:"systemdBoot"`
	InitBinary  string `yaml:"initBinary"`
	Cmdline     string `yaml:"cmdline"`
	Extraction  string `yaml:"extraction"`
	Hostname    string `yaml:"hostname"`
	Busybox     string `yaml:"busybox"`
	OpenSSL     string `yaml:"openssl"`

	Network NetworkSection `yaml:"network"`
	Restart RestartSection `yaml:"restart"`
	SSH     SSHSection     `yaml:"ssh"`

	RootPassword     string `yaml:"rootPassword"`
	RootPasswordFile string `yaml:"rootPasswordFile"`
}

type NetworkSection struct {
	Mode    string   `yaml:"mode"`
	IP      string   `yaml:"ip"`
	Gateway string   `yaml:"gateway"`
	DNS     []string `yaml:"dns"`
}

type RestartSection struct {
	Policy     string `yaml:"policy"`
	MaxRetries *int   `yaml:"maxRetries"`
	Backoff    string `yaml:"backoff"`
}

type SSHSection struct {
	Enabled        *bool    `yaml:"enabled"`
	Port           *int     `yaml:"port"`
	PasswordAuth   *bool    `yaml:"passwordAuth"`
	AuthorizedKeys []string `yaml:"authorizedKeys"`
	SSHD           string   `yaml:"sshd"`
	SSHDSession    string   `yaml:"sshdSession"`
	SSHKeygen      string   `yaml:"sshKeygen"`
}

type RunSection struct {
	Memory    *int   `yaml:"memory"`
	CPUs      *int   `yaml:"cpus"`
	Firmware  string `yaml:"firmware"`
	KVM       *bool  `yaml:"kvm"`
	Net       string `yaml:"net"`
	Bridge    string `yaml:"bridge"`
	Shell     *bool  `yaml:"shell"`
	ExtraArgs string `yaml:"extraArgs"`
}

type NomadSection struct {
	ArtifactURL      string   `yaml:"artifactURL"`
	ArtifactChecksum string   `yaml:"artifactChecksum"`
	Name             string   `yaml:"name"`
	Datacenters      []string `yaml:"datacenters"`
	Memory           *int     `yaml:"memory"`
	CPUs             *int     `yaml:"cpus"`
	KVM              *bool    `yaml:"kvm"`
	KernelURL        string   `yaml:"kernelURL"`
	InitramfsURL     string   `yaml:"initramfsURL"`
	Firmware         string   `yaml:"firmware"`
	Net              string   `yaml:"net"`
	Bridge           string   `yaml:"bridge"`
	VMIP             string   `yaml:"vmIP"`
	VMGateway        string   `yaml:"vmGateway"`
	VMDNS            string   `yaml:"vmDNS"`
	Format           string   `yaml:"format"`
}

type ProxmoxSection struct {
	VMID      *int   `yaml:"vmid"`
	Name      string `yaml:"name"`
	Storage   string `yaml:"storage"`
	ImagePath string `yaml:"imagePath"`
	Memory    *int   `yaml:"memory"`
	CPUs      *int   `yaml:"cpus"`
	Bridge    string `yaml:"bridge"`
	Start     *bool  `yaml:"start"`
}

// Load reads and strictly parses a YAML config file. Unknown fields are
// rejected so typos fail loudly instead of being silently ignored.
func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	var f File
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		if errors.Is(err, io.EOF) {
			return &f, nil // empty file = empty config
		}
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	return &f, nil
}

// Discover returns the path of a config file in the current directory, or ""
// when none exists.
func Discover() string {
	for _, name := range discoverNames {
		if st, err := os.Stat(name); err == nil && st.Mode().IsRegular() {
			return name
		}
	}
	return ""
}

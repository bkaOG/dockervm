// Package initconfig defines /dockervm/config.json, the file baked into a VM
// image that tells dockervm-init (PID 1) how to start the workload.
package initconfig

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Dir is the directory inside the VM root filesystem holding dockervm data.
const Dir = "/dockervm"

// ConfigPath is the absolute path of the config file inside the VM.
const ConfigPath = Dir + "/config.json"

// InitPath is the absolute path of the injected init binary inside the VM.
const InitPath = "/dockervm-init"

// Config mirrors the relevant parts of a Docker image config.
type Config struct {
	Entrypoint []string `json:"entrypoint,omitempty"`
	Cmd        []string `json:"cmd,omitempty"`
	Env        []string `json:"env,omitempty"`
	WorkingDir string   `json:"workingDir,omitempty"`
	User       string   `json:"user,omitempty"`
}

// Argv returns the full command line: entrypoint followed by cmd.
func (c Config) Argv() []string {
	argv := make([]string, 0, len(c.Entrypoint)+len(c.Cmd))
	argv = append(argv, c.Entrypoint...)
	argv = append(argv, c.Cmd...)
	return argv
}

// Validate ensures the config describes something runnable.
func (c Config) Validate() error {
	if len(c.Argv()) == 0 {
		return fmt.Errorf("image has neither an entrypoint nor a cmd; nothing to run in the VM")
	}
	return nil
}

// Write serializes cfg to <rootfs>/dockervm/config.json.
func Write(rootfs string, cfg Config) error {
	dir := filepath.Join(rootfs, Dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(rootfs, Dir, "config.json"), append(data, '\n'), 0o644)
}

// Load reads a config file from an absolute path (used by dockervm-init and
// by tests).
func Load(path string) (Config, error) {
	var cfg Config
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", path, err)
	}
	return cfg, nil
}

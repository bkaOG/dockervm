package config

import (
	"os"
	"path/filepath"
	"testing"
)

func writeConfig(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	path := writeConfig(t, dir, "dockervm.yaml", `
build:
  image: nginx:alpine
  output: out/nginx
  diskSize: 2G
  network:
    mode: static
    ip: 10.0.0.5/24
    dns: [1.1.1.1, 8.8.8.8]
  restart:
    policy: always
    maxRetries: 5
    backoff: 2s
  ssh:
    enabled: true
    port: 2222
    passwordAuth: false
    authorizedKeys:
      - ssh-ed25519 AAAA test
run:
  memory: 1024
  kvm: false
`)
	f, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if f.Build.Image != "nginx:alpine" || f.Build.DiskSize != "2G" {
		t.Errorf("build = %+v", f.Build)
	}
	if f.Build.Network.Mode != "static" || f.Build.Network.IP != "10.0.0.5/24" {
		t.Errorf("network = %+v", f.Build.Network)
	}
	if len(f.Build.Network.DNS) != 2 || f.Build.Network.DNS[1] != "8.8.8.8" {
		t.Errorf("dns = %v", f.Build.Network.DNS)
	}
	if f.Build.Restart.MaxRetries == nil || *f.Build.Restart.MaxRetries != 5 {
		t.Errorf("maxRetries = %v", f.Build.Restart.MaxRetries)
	}
	if f.Build.SSH.Enabled == nil || !*f.Build.SSH.Enabled {
		t.Errorf("ssh.enabled = %v", f.Build.SSH.Enabled)
	}
	if f.Build.SSH.PasswordAuth == nil || *f.Build.SSH.PasswordAuth {
		t.Errorf("ssh.passwordAuth: explicit false must be respected, got %v", f.Build.SSH.PasswordAuth)
	}
	if *f.Build.SSH.Port != 2222 {
		t.Errorf("ssh.port = %v", f.Build.SSH.Port)
	}
	if f.Run.KVM == nil || *f.Run.KVM {
		t.Errorf("run.kvm: explicit false must be respected, got %v", f.Run.KVM)
	}
	if *f.Run.Memory != 1024 {
		t.Errorf("run.memory = %v", f.Run.Memory)
	}
}

func TestLoadUnknownFieldRejected(t *testing.T) {
	dir := t.TempDir()
	path := writeConfig(t, dir, "bad.yaml", "build:\n  diskSizee: 2G\n")
	if _, err := Load(path); err == nil {
		t.Error("expected error for unknown field (typo)")
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("expected error for missing file")
	}
}

func TestLoadEmptyFile(t *testing.T) {
	dir := t.TempDir()
	path := writeConfig(t, dir, "empty.yaml", "")
	f, err := Load(path)
	if err != nil {
		t.Fatalf("Load empty: %v", err)
	}
	if f.Build.Image != "" || f.Run.Memory != nil {
		t.Errorf("empty config should be all zero values: %+v", f)
	}
}

func TestDiscover(t *testing.T) {
	dir := t.TempDir()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)

	if got := Discover(); got != "" {
		t.Errorf("Discover with no file = %q, want empty", got)
	}
	writeConfig(t, dir, "dockervm.yml", "build:\n  image: x\n")
	if got := Discover(); got != "dockervm.yml" {
		t.Errorf("Discover = %q, want dockervm.yml", got)
	}
	writeConfig(t, dir, "dockervm.yaml", "build:\n  image: y\n")
	if got := Discover(); got != "dockervm.yaml" {
		t.Errorf("Discover = %q, want dockervm.yaml (preferred)", got)
	}
}

func TestLoadArch(t *testing.T) {
	dir := t.TempDir()
	path := writeConfig(t, dir, "arch.yaml", "build:\n  arch: aarch64\n")
	f, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if f.Build.Arch != "aarch64" {
		t.Errorf("build.arch = %q, want aarch64", f.Build.Arch)
	}
}

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bkaOG/dockervm/internal/initconfig"
)

func TestParseCmdline(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cmdline")
	content := "root=PARTUUID=abc rw init=/dockervm-init console=ttyS0 " +
		"dockervm.net=static dockervm.ip=10.0.0.5/24 dockervm.gw=10.0.0.1 " +
		"dockervm.dns=1.1.1.1,8.8.8.8 dockervm.shell=1 dockervm.hostname=web1"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	ov, err := parseCmdline(path)
	if err != nil {
		t.Fatalf("parseCmdline: %v", err)
	}
	want := map[string]string{
		"dockervm.net":      "static",
		"dockervm.ip":       "10.0.0.5/24",
		"dockervm.gw":       "10.0.0.1",
		"dockervm.dns":      "1.1.1.1,8.8.8.8",
		"dockervm.shell":    "1",
		"dockervm.hostname": "web1",
	}
	if len(ov) != len(want) {
		t.Errorf("overrides = %v, want %v", ov, want)
	}
	for k, v := range want {
		if ov[k] != v {
			t.Errorf("ov[%q] = %q, want %q", k, ov[k], v)
		}
	}
	// Non-dockervm keys must be ignored.
	if _, ok := ov["root"]; ok {
		t.Error("non-dockervm key leaked into overrides")
	}
}

func TestApplyOverrides(t *testing.T) {
	cfg := initconfig.Config{
		Hostname: "dockervm",
		Network:  initconfig.NetworkConfig{Mode: "dhcp"},
	}
	applyOverrides(&cfg, map[string]string{
		"dockervm.ip":       "10.0.0.5/24",
		"dockervm.gw":       "10.0.0.1",
		"dockervm.dns":      "1.1.1.1,8.8.8.8",
		"dockervm.hostname": "web1",
	})
	// Setting dockervm.ip implies static mode.
	if cfg.Network.Mode != "static" {
		t.Errorf("mode = %q, want static", cfg.Network.Mode)
	}
	if cfg.Network.Address != "10.0.0.5/24" || cfg.Network.Gateway != "10.0.0.1" {
		t.Errorf("network = %+v", cfg.Network)
	}
	if len(cfg.Network.DNS) != 2 || cfg.Network.DNS[1] != "8.8.8.8" {
		t.Errorf("dns = %v", cfg.Network.DNS)
	}
	if cfg.Hostname != "web1" {
		t.Errorf("hostname = %q", cfg.Hostname)
	}

	// Explicit net override wins.
	cfg2 := initconfig.Config{Network: initconfig.NetworkConfig{Mode: "dhcp"}}
	applyOverrides(&cfg2, map[string]string{"dockervm.net": "none"})
	if cfg2.Network.Mode != "none" {
		t.Errorf("mode = %q, want none", cfg2.Network.Mode)
	}

	// SSH override toggles the server at boot.
	cfg3 := initconfig.Config{SSH: initconfig.SSHConfig{Enabled: true}}
	applyOverrides(&cfg3, map[string]string{"dockervm.ssh": "0"})
	if cfg3.SSH.Enabled {
		t.Error("dockervm.ssh=0 should disable SSH")
	}
	applyOverrides(&cfg3, map[string]string{"dockervm.ssh": "1"})
	if !cfg3.SSH.Enabled {
		t.Error("dockervm.ssh=1 should enable SSH")
	}
}

func TestFirstNonLoInterface(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"lo", "eth0"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	iface, err := firstNonLoInterface(dir)
	if err != nil {
		t.Fatalf("firstNonLoInterface: %v", err)
	}
	if iface != "eth0" {
		t.Errorf("iface = %q, want eth0", iface)
	}

	empty := t.TempDir()
	if err := os.Mkdir(filepath.Join(empty, "lo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := firstNonLoInterface(empty); err == nil {
		t.Error("expected error when only lo exists")
	}
}

func TestConfigureNetworkNone(t *testing.T) {
	cfg := initconfig.Config{Network: initconfig.NetworkConfig{Mode: "none"}}
	svc, err := configureNetwork(cfg, nil)
	if err != nil {
		t.Errorf("mode=none should not require busybox: %v", err)
	}
	if svc != nil {
		t.Error("mode=none must not return a background service")
	}
}

func TestConfigureNetworkMissingBusybox(t *testing.T) {
	cfg := initconfig.Config{Network: initconfig.NetworkConfig{Mode: "dhcp"}}
	// busybox.GuestPath (/bin/busybox) does not exist in the test
	// environment's root — but guard against hosts that have one.
	if _, err := os.Stat("/bin/busybox"); err == nil {
		t.Skip("host has /bin/busybox; cannot test missing-busybox path")
	}
	if _, err := configureNetwork(cfg, nil); err == nil {
		t.Error("expected error when busybox is missing")
	}
}

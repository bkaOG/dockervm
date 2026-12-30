package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/bkaOG/dockervm/internal/busybox"
	"github.com/bkaOG/dockervm/internal/initconfig"
)

// parseCmdline parses a kernel command line into a map of dockervm.*
// overrides. Only keys with the "dockervm." prefix are kept; the prefix is
// retained in the map keys (lookups use the full "dockervm.*" key). Values
// may be comma-separated for list-like keys (dns).
func parseCmdline(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, field := range strings.Fields(string(data)) {
		key, value, _ := strings.Cut(field, "=")
		if !strings.HasPrefix(key, "dockervm.") {
			continue
		}
		out[key] = value
	}
	return out, nil
}

// applyOverrides applies dockervm.* kernel command line overrides on top of
// the baked-in config.
func applyOverrides(cfg *initconfig.Config, ov map[string]string) {
	if v, ok := ov["dockervm.net"]; ok {
		cfg.Network.Mode = v
	}
	if v, ok := ov["dockervm.ip"]; ok {
		cfg.Network.Address = v
		cfg.Network.Mode = "static"
	}
	if v, ok := ov["dockervm.gw"]; ok {
		cfg.Network.Gateway = v
	}
	if v, ok := ov["dockervm.dns"]; ok {
		cfg.Network.DNS = strings.Split(v, ",")
	}
	if v, ok := ov["dockervm.hostname"]; ok && v != "" {
		cfg.Hostname = v
	}
	if v, ok := ov["dockervm.ssh"]; ok {
		cfg.SSH.Enabled = v == "1" || v == "true"
	}
}

// setHostname sets the guest hostname (best effort).
func setHostname(hostname string) {
	if hostname == "" {
		hostname = "dockervm"
	}
	if err := syscall.Sethostname([]byte(hostname)); err != nil {
		logf("set hostname %q failed: %v", hostname, err)
	}
}

// ensureHosts writes a minimal /etc/hosts if the image does not provide one.
func ensureHosts(hostname string) {
	if hostname == "" {
		hostname = "dockervm"
	}
	const path = "/etc/hosts"
	if _, err := os.Stat(path); err == nil {
		return
	}
	content := "127.0.0.1\tlocalhost\n127.0.1.1\t" + hostname + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		logf("write %s failed: %v", path, err)
	}
}

// configureNetwork brings up the guest NIC according to the config: loopback
// always, then DHCP (busybox udhcpc in the background) or a static address.
// Requires busybox in the image unless mode is "none". In DHCP mode it
// returns the udhcpc background service so the caller can supervise it;
// otherwise the returned service is nil.
func configureNetwork(cfg initconfig.Config, ov map[string]string) (*bgService, error) {
	mode := cfg.Network.Mode
	if mode == "" {
		mode = "dhcp"
	}
	if mode == "none" {
		logf("networking disabled (mode=none)")
		return nil, nil
	}
	bb := busybox.GuestPath
	if _, err := os.Stat(bb); err != nil {
		return nil, fmt.Errorf("busybox not found at %s; cannot configure networking", bb)
	}

	if err := runBusybox(bb, "ip", "link", "set", "lo", "up"); err != nil {
		logf("bringing up lo failed: %v", err)
	}
	iface, err := firstNonLoInterface("/sys/class/net")
	if err != nil {
		return nil, err
	}
	logf("configuring interface %s (mode=%s)", iface, mode)
	if err := runBusybox(bb, "ip", "link", "set", iface, "up"); err != nil {
		return nil, fmt.Errorf("bring %s up: %w", iface, err)
	}

	switch mode {
	case "dhcp":
		return startDHCP(bb, iface)
	case "static":
		return nil, configureStatic(bb, iface, cfg.Network)
	default:
		return nil, fmt.Errorf("unknown network mode %q", mode)
	}
}

// firstNonLoInterface returns the first non-loopback interface name found in
// the given sysfs class directory (e.g. /sys/class/net).
func firstNonLoInterface(sysfsDir string) (string, error) {
	entries, err := os.ReadDir(sysfsDir)
	if err != nil {
		return "", fmt.Errorf("list interfaces: %w", err)
	}
	for _, e := range entries {
		if e.Name() != "lo" {
			return e.Name(), nil
		}
	}
	return "", fmt.Errorf("no non-loopback interface found in %s", sysfsDir)
}

// startDHCP starts busybox udhcpc in the background and waits (up to 15s)
// for an IPv4 address to appear on the interface. The returned service is
// supervised by runChild: if udhcpc exits later (e.g. lease lost), it is
// restarted with backoff so the guest does not silently lose networking.
func startDHCP(bb, iface string) (*bgService, error) {
	svc := &bgService{name: "udhcpc"}
	svc.start = func() (*exec.Cmd, error) {
		cmd := exec.Command(bb, "udhcpc",
			"-i", iface,
			"-s", busybox.UdhcpcScriptPath,
			"-p", "/run/udhcpc."+iface+".pid",
		)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		logf("udhcpc started on %s (pid %d)", iface, cmd.Process.Pid)
		return cmd, nil
	}
	cmd, err := svc.start()
	if err != nil {
		return nil, fmt.Errorf("start udhcpc: %w", err)
	}
	svc.cmd = cmd

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if hasIPv4Address(bb, iface) {
			logf("interface %s has an IPv4 address", iface)
			return svc, nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	logf("warning: no IPv4 address on %s after 15s; starting workload anyway", iface)
	return svc, nil
}

// configureStatic assigns a static address, gateway, and DNS servers.
func configureStatic(bb, iface string, nc initconfig.NetworkConfig) error {
	if nc.Address == "" {
		return fmt.Errorf("static mode requires an address (dockervm.ip or build --ip)")
	}
	if err := runBusybox(bb, "ip", "addr", "add", nc.Address, "dev", iface); err != nil {
		return fmt.Errorf("assign %s: %w", nc.Address, err)
	}
	if nc.Gateway != "" {
		if err := runBusybox(bb, "ip", "route", "add", "default", "via", nc.Gateway); err != nil {
			return fmt.Errorf("add default route via %s: %w", nc.Gateway, err)
		}
	}
	if len(nc.DNS) > 0 {
		var b strings.Builder
		for _, d := range nc.DNS {
			b.WriteString("nameserver " + d + "\n")
		}
		if err := os.WriteFile("/etc/resolv.conf", []byte(b.String()), 0o644); err != nil {
			logf("write /etc/resolv.conf failed: %v", err)
		}
	}
	logf("static address %s configured on %s", nc.Address, iface)
	return nil
}

// hasIPv4Address reports whether the interface has an IPv4 address, using
// busybox ip.
func hasIPv4Address(bb, iface string) bool {
	out, err := exec.Command(bb, "ip", "-4", "-o", "addr", "show", "dev", iface).Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "inet ")
}

func runBusybox(bb string, args ...string) error {
	cmd := exec.Command(bb, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("busybox %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

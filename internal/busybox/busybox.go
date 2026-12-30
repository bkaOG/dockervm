// Package busybox locates a static busybox binary and injects it into a VM
// rootfs together with applet symlinks and the udhcpc lease script. busybox
// provides the guest's shell and its network configuration tooling (ip,
// ifconfig, route, udhcpc).
package busybox

import (
	"context"
	"debug/elf"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bkaOG/dockervm/internal/runner"
)

// GuestPath is where the busybox binary lives inside the VM.
const GuestPath = "/bin/busybox"

// UdhcpcScriptPath is where the DHCP lease script lives inside the VM.
const UdhcpcScriptPath = "/etc/udhcpc/dockervm.script"

// applets is the curated set of busybox applets symlinked into the guest.
// sh provides the interactive shell; the network applets are used by
// dockervm-init; the rest are for debugging inside the VM.
var applets = []struct {
	name string
	dir  string
}{
	{"sh", "/bin"}, {"bash", "/bin"}, {"ash", "/bin"},
	{"ls", "/bin"}, {"cat", "/bin"}, {"echo", "/bin"}, {"cp", "/bin"},
	{"mv", "/bin"}, {"rm", "/bin"}, {"mkdir", "/bin"}, {"ln", "/bin"},
	{"chmod", "/bin"}, {"chown", "/bin"}, {"ps", "/bin"}, {"top", "/bin"},
	{"kill", "/bin"}, {"sleep", "/bin"}, {"env", "/bin"}, {"id", "/bin"},
	{"which", "/bin"}, {"vi", "/bin"}, {"less", "/bin"}, {"head", "/bin"},
	{"tail", "/bin"}, {"grep", "/bin"}, {"find", "/bin"}, {"tar", "/bin"},
	{"gzip", "/bin"}, {"df", "/bin"}, {"free", "/bin"}, {"dmesg", "/bin"},
	{"hostname", "/bin"}, {"ping", "/bin"}, {"wget", "/bin"}, {"nc", "/bin"},
	{"netstat", "/bin"}, {"nslookup", "/bin"}, {"mount", "/bin"},
	{"umount", "/bin"}, {"date", "/bin"}, {"true", "/bin"}, {"false", "/bin"},
	{"ip", "/sbin"}, {"ifconfig", "/sbin"}, {"route", "/sbin"},
	{"udhcpc", "/sbin"}, {"ifup", "/sbin"}, {"ifdown", "/sbin"},
	{"sysctl", "/sbin"}, {"mdev", "/sbin"},
}

// UdhcpcScript is the busybox udhcpc lease script installed into the guest.
// udhcpc invokes it with $1 = bound|renew|deconfig and lease data in env vars.
// Existing IPv4 addresses are flushed before configuring the new lease so a
// changed address on renew does not leave stale addresses behind.
const UdhcpcScript = `#!/bin/sh
# dockervm udhcpc lease script (busybox udhcpc protocol)
case "$1" in
  bound|renew)
    ip -4 addr flush dev "$interface" 2>/dev/null
    ifconfig "$interface" "$ip" netmask "${subnet:-255.255.255.0}" up
    if [ -n "$router" ]; then
      set -- $router
      route del default 2>/dev/null
      route add default gw "$1" dev "$interface"
    fi
    if [ -n "$dns" ]; then
      : > /etc/resolv.conf
      for d in $dns; do
        echo "nameserver $d" >> /etc/resolv.conf
      done
    fi
    ;;
  deconfig)
    ifconfig "$interface" 0.0.0.0 down 2>/dev/null
    ;;
esac
exit 0
`

// Find locates a busybox binary. An explicit path wins; otherwise well-known
// locations are searched, preferring static binaries.
func Find(explicit string) (path string, static bool, err error) {
	return FindLike(explicit, "busybox", []string{
		"/usr/lib/initramfs-tools/bin/busybox", // Debian/Ubuntu static busybox
		"/bin/busybox",
		"/usr/bin/busybox",
		"/sbin/busybox",
		"/usr/sbin/busybox",
	})
}

// FindLike locates a binary by name. An explicit path wins; otherwise the
// candidate paths are searched, preferring static ELF binaries. When an
// explicit path is given but its ELF type cannot be verified, it is returned
// with static=false and no error so the caller can decide how to warn.
func FindLike(explicit, name string, candidates []string) (path string, static bool, err error) {
	if explicit != "" {
		st, err := os.Stat(explicit)
		if err != nil || !st.Mode().IsRegular() {
			return "", false, fmt.Errorf("%s not found at %s", name, explicit)
		}
		s, err := IsStaticELF(explicit)
		if err != nil {
			return explicit, false, nil // unverifiable; caller decides
		}
		return explicit, s, nil
	}
	for _, c := range candidates {
		st, err := os.Stat(c)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		s, err := IsStaticELF(c)
		if err == nil && s {
			return c, true, nil
		}
		if path == "" {
			path, static = c, false
		}
	}
	if path == "" {
		return "", false, fmt.Errorf("no %s found in %v; install it or pass an explicit path", name, candidates)
	}
	return path, static, nil
}

// IsStaticELF reports whether the file at path is a statically linked ELF
// binary (no PT_INTERP segment). A non-ELF file returns an error.
func IsStaticELF(path string) (bool, error) {
	f, err := elf.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			return false, nil
		}
	}
	return true, nil
}

// ListApplets runs `busybox --list` on the build host and returns the set of
// available applet names. It returns nil when the query fails, in which case
// callers should fall back to symlinking the full curated set.
func ListApplets(ctx context.Context, r runner.Runner, busyboxPath string) map[string]bool {
	out, err := r.Output(ctx, runner.Command{Name: busyboxPath, Args: []string{"--list"}})
	if err != nil {
		return nil
	}
	set := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		if name := strings.TrimSpace(line); name != "" {
			set[name] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

// Inject installs busybox into the rootfs: the binary at /bin/busybox,
// applet symlinks in /bin and /sbin, and the udhcpc lease script. When
// availableApplets is non-nil, only applets present in that set are
// symlinked (queried from `busybox --list` by the caller) so builds with a
// reduced applet set don't get dangling links.
func Inject(rootfs, busyboxPath string, availableApplets map[string]bool) error {
	data, err := os.ReadFile(busyboxPath)
	if err != nil {
		return fmt.Errorf("read busybox: %w", err)
	}
	binDir := filepath.Join(rootfs, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	dest := filepath.Join(rootfs, "bin", "busybox")
	if err := os.WriteFile(dest, data, 0o755); err != nil {
		return fmt.Errorf("install busybox: %w", err)
	}
	for _, a := range applets {
		if availableApplets != nil && !availableApplets[a.name] {
			continue
		}
		dir := filepath.Join(rootfs, a.dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		link := filepath.Join(dir, a.name)
		// Relative symlink so it resolves inside the VM regardless of
		// mount points: /bin/x -> busybox, /sbin/x -> ../bin/busybox.
		// Note: this intentionally replaces same-named binaries from the
		// application image (e.g. its /bin/sh) with busybox applets.
		target := "busybox"
		if a.dir == "/sbin" {
			target = "../bin/busybox"
		}
		if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("replace %s with busybox applet: %w", link, err)
		}
		if err := os.Symlink(target, link); err != nil {
			return fmt.Errorf("symlink %s: %w", link, err)
		}
	}
	scriptDir := filepath.Join(rootfs, "etc", "udhcpc")
	if err := os.MkdirAll(scriptDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(rootfs, "etc", "udhcpc", "dockervm.script"), []byte(UdhcpcScript), 0o755); err != nil {
		return fmt.Errorf("install udhcpc script: %w", err)
	}
	return nil
}

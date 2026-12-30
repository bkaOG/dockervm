package main

import (
	"os"
	"os/exec"
	"time"

	"github.com/bkaOG/dockervm/internal/initconfig"
	"github.com/bkaOG/dockervm/internal/ssh"
)

// bgService is a background daemon (e.g. sshd, udhcpc) that dockervm-init
// supervises alongside the workload: if it exits, it is restarted with
// exponential backoff unless a shutdown is in progress.
type bgService struct {
	name  string
	cmd   *exec.Cmd
	start func() (*exec.Cmd, error)

	// failures counts consecutive restart attempts; nextRetry is the
	// earliest time the next restart may happen (zero = due immediately).
	failures  int
	nextRetry time.Time
}

// serviceBackoff returns the delay before restarting a failed background
// service: 1s, 2s, 4s, ... capped at 30s.
func serviceBackoff(failures int) time.Duration {
	d := time.Second
	for i := 1; i < failures && d < 30*time.Second; i++ {
		d *= 2
	}
	if d > 30*time.Second {
		return 30 * time.Second
	}
	return d
}

// sshdArgs builds the sshd argument list: foreground mode (-D) so init can
// supervise it, logging to stderr (-e) which ends up on the serial console,
// and the generated configuration.
func sshdArgs(cfg initconfig.SSHConfig) []string {
	return []string{"-D", "-e", "-f", ssh.GuestConfigPath}
}

// ensurePrivsepDirs creates the privilege-separation directories sshd needs.
// The exact path is compile-time and varies by distro, so create the common
// ones; /run is tmpfs, hence this must happen at boot, not at build time.
func ensurePrivsepDirs() {
	for _, dir := range []string{"/run/sshd", "/var/empty", "/var/run/sshd"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			logf("ssh: create %s failed: %v", dir, err)
		}
	}
}

// startSSHD starts the OpenSSH server in the background and returns a
// service handle for supervision. Returns nil when sshd is not present in
// the image or fails to start.
func startSSHD(cfg initconfig.SSHConfig) *bgService {
	if _, err := os.Stat(ssh.GuestSSHDPath); err != nil {
		logf("ssh: sshd not found at %s; SSH disabled", ssh.GuestSSHDPath)
		return nil
	}
	ensurePrivsepDirs()
	svc := &bgService{name: "sshd"}
	svc.start = func() (*exec.Cmd, error) {
		cmd := exec.Command(ssh.GuestSSHDPath, sshdArgs(cfg)...)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		port := cfg.Port
		if port <= 0 {
			port = 22
		}
		logf("ssh: sshd listening on port %d (pid %d, passwordAuth=%v, post-quantum KEX enabled)",
			port, cmd.Process.Pid, cfg.PasswordAuth)
		return cmd, nil
	}
	cmd, err := svc.start()
	if err != nil {
		logf("ssh: failed to start sshd: %v", err)
		return nil
	}
	svc.cmd = cmd
	return svc
}

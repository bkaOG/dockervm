package main

import (
	"os"
	"os/exec"

	"github.com/bkaOG/dockervm/internal/initconfig"
	"github.com/bkaOG/dockervm/internal/ssh"
)

// bgService is a background daemon (e.g. sshd) that dockervm-init supervises
// alongside the workload: if it exits, it is restarted unless a shutdown is
// in progress.
type bgService struct {
	name  string
	cmd   *exec.Cmd
	start func() (*exec.Cmd, error)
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

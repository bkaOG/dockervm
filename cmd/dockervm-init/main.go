// Command dockervm-init is the static PID 1 injected into generated VM
// images. It mounts the basic filesystems, configures the guest network,
// reads /dockervm/config.json, and supervises the image's entrypoint/cmd:
// restarting it according to the configured restart policy, forwarding
// signals, reaping orphaned zombies, and powering the VM off when the
// workload is done.
//
// Kernel command line overrides (dockervm.*) take precedence over the
// baked-in config, e.g.:
//
//	dockervm.net=static dockervm.ip=10.0.0.5/24 dockervm.gw=10.0.0.1
//	dockervm.dns=1.1.1.1 dockervm.hostname=web1 dockervm.shell=1
package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/bkaOG/dockervm/internal/initconfig"
)

var version = "dev"

const defaultPath = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// startTime anchors the uptime prefix in log lines so boot events can be
// correlated on the serial console.
var startTime = time.Now()

// stopping is set when dockervm-init receives a shutdown signal; the
// restart policy is then ignored and the VM powers off.
var stopping atomic.Bool

func logf(format string, args ...any) {
	prefix := fmt.Sprintf("dockervm-init [+%.1fs] ", time.Since(startTime).Seconds())
	fmt.Fprintf(os.Stdout, prefix+format+"\n", args...)
}

func mountAll() {
	mounts := []struct {
		source, target, fstype, data string
	}{
		{"proc", "/proc", "proc", ""},
		{"sysfs", "/sys", "sysfs", ""},
		{"devtmpfs", "/dev", "devtmpfs", "mode=0755"},
		{"tmpfs", "/tmp", "tmpfs", "mode=1777"},
		{"tmpfs", "/run", "tmpfs", "mode=0755"},
	}
	for _, m := range mounts {
		if err := syscall.Mount(m.source, m.target, m.fstype, 0, m.data); err != nil && err != syscall.EBUSY {
			logf("mount %s on %s failed: %v", m.fstype, m.target, err)
		}
	}
	// devpts is needed for interactive SSH sessions (sshd allocates ptys).
	if err := os.MkdirAll("/dev/pts", 0o755); err == nil {
		if err := syscall.Mount("devpts", "/dev/pts", "devpts", 0, "mode=0620,ptmxmode=0666"); err != nil && err != syscall.EBUSY {
			logf("mount devpts failed: %v", err)
		}
	}
	if _, err := os.Lstat("/dev/ptmx"); os.IsNotExist(err) {
		if err := os.Symlink("/dev/pts/ptmx", "/dev/ptmx"); err != nil {
			logf("create /dev/ptmx symlink failed: %v", err)
		}
	}
}

func main() {
	if os.Getpid() != 1 {
		logf("warning: not running as PID 1 (pid=%d); continuing for testing", os.Getpid())
	}
	mountAll()

	overrides, err := parseCmdline("/proc/cmdline")
	if err != nil {
		logf("cannot parse /proc/cmdline: %v", err)
	}

	cfg, err := initconfig.Load(initconfig.ConfigPath)
	if err != nil {
		logf("cannot load %s: %v", initconfig.ConfigPath, err)
		poweroff(1)
	}
	applyOverrides(&cfg, overrides)

	setHostname(cfg.Hostname)
	ensureHosts(cfg.Hostname)
	if err := configureNetwork(cfg, overrides); err != nil {
		logf("network configuration failed: %v", err)
	}

	var sshdSvc *bgService
	if cfg.SSH.Enabled {
		sshdSvc = startSSHD(cfg.SSH)
	}

	if overrides["dockervm.shell"] == "1" {
		runShell()
		poweroff(0)
	}

	argv := cfg.Argv()
	if len(argv) == 0 {
		logf("config has neither entrypoint nor cmd; nothing to run")
		poweroff(1)
	}

	env := cfg.Env
	if !hasEnv(env, "PATH") {
		env = append([]string{defaultPath}, env...)
	}

	var cred *syscall.Credential
	if cfg.User != "" {
		cred, err = parseUser(cfg.User)
		if err != nil {
			logf("invalid user %q: %v", cfg.User, err)
			poweroff(1)
		}
	}

	for attempt := 1; ; attempt++ {
		code := runChild(argv, env, cfg.WorkingDir, cred, sshdSvc)
		if stopping.Load() {
			logf("shutdown requested; not restarting")
			poweroff(code)
		}
		if !shouldRestart(cfg.Restart, code, attempt) {
			poweroff(code)
		}
		delay := restartBackoff(cfg.Restart, attempt)
		logf("restarting workload in %s (attempt %d)", delay, attempt+1)
		time.Sleep(delay)
	}
}

// runChild starts the workload, forwards signals to its process group,
// reaps all children (including orphaned grandchildren and background
// services), supervises the optional background service, and returns the
// workload's exit code.
func runChild(argv []string, env []string, dir string, cred *syscall.Credential, svc *bgService) int {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = env
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cred != nil {
		cmd.SysProcAttr.Credential = cred
	}

	if err := cmd.Start(); err != nil {
		logf("failed to start %v: %v", argv, err)
		return 127
	}
	logf("started %v (pid %d)", argv, cmd.Process.Pid)

	sigs := make(chan os.Signal, 8)
	signal.Notify(sigs,
		syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT,
		syscall.SIGUSR1, syscall.SIGUSR2,
	)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case s := <-sigs:
				sig, ok := s.(syscall.Signal)
				if !ok {
					continue
				}
				if sig == syscall.SIGTERM || sig == syscall.SIGINT {
					stopping.Store(true)
				}
				// Negative pid targets the child's process group (Setsid).
				_ = syscall.Kill(-cmd.Process.Pid, sig)
			}
		}
	}()
	defer func() {
		signal.Stop(sigs)
		close(done)
	}()

	for {
		var ws syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &ws, 0, nil)
		if err == syscall.ECHILD {
			logf("no children left")
			return 1
		}
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			logf("wait4 failed: %v", err)
			return 1
		}
		if pid == cmd.Process.Pid {
			code := exitCodeOf(ws)
			logf("workload exited (code %d)", code)
			return code
		}
		if svc != nil && svc.cmd != nil && pid == svc.cmd.Process.Pid {
			logf("%s exited unexpectedly", svc.name)
			if !stopping.Load() {
				if c, err := svc.start(); err != nil {
					logf("%s restart failed: %v", svc.name, err)
				} else {
					svc.cmd = c
					logf("%s restarted (pid %d)", svc.name, c.Process.Pid)
				}
			}
			continue
		}
		// Any other pid is a background child (e.g. udhcpc) or an orphaned
		// grandchild being reaped; keep waiting.
	}
}

// runShell starts an interactive busybox shell on the console with a
// controlling terminal (job control, Ctrl-C, etc.). Used when the kernel
// command line contains dockervm.shell=1.
func runShell() {
	shell := "/bin/busybox"
	if _, err := os.Stat(shell); err != nil {
		logf("busybox not found at %s; cannot start shell", shell)
		return
	}
	logf("starting interactive shell (dockervm.shell=1)")
	cmd := exec.Command(shell, "sh")
	cmd.Env = []string{defaultPath, "HOME=/root", "TERM=linux"}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0, // child fd 0 = the serial console
	}
	if err := cmd.Run(); err != nil {
		logf("shell exited: %v", err)
	}
}

func hasEnv(env []string, key string) bool {
	prefix := key + "="
	for _, e := range env {
		if len(e) > len(prefix) && e[:len(prefix)] == prefix {
			return true
		}
	}
	return false
}

func exitCodeOf(ws syscall.WaitStatus) int {
	switch {
	case ws.Exited():
		return ws.ExitStatus()
	case ws.Signaled():
		return 128 + int(ws.Signal())
	default:
		return 1
	}
}

// poweroff terminates the VM. QEMU exits when the guest powers down, which
// makes the workload's lifetime equal the VM's lifetime (useful for Nomad
// batch-style scheduling).
func poweroff(code int) {
	logf("powering off (workload exit code %d)", code)
	syscall.Sync()
	const (
		magic1      = 0xfee1dead
		magic2      = 0x28121969
		cmdPowerOff = 0x4321fedc
	)
	syscall.Syscall6(syscall.SYS_REBOOT, magic1, magic2, cmdPowerOff, 0, 0, 0)
	// Reaching this point means the reboot syscall failed (e.g. not PID 1
	// during testing).
	os.Exit(code)
}

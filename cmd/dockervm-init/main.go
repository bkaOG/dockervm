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
	"sync"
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

// childPGID is the process group of the currently running workload (or
// interactive shell); 0 when no child is running. Signals received by
// PID 1 are forwarded to this group.
var childPGID atomic.Int64

// stopCh is closed exactly once when a shutdown signal (SIGTERM/SIGINT)
// arrives, so restart backoff sleeps can abort promptly.
var stopCh = make(chan struct{})
var stopOnce sync.Once

// watchSignals installs the process-wide signal handler exactly once and
// keeps it active for the entire lifetime — including restart backoff and
// boot, where the kernel would otherwise ignore default-action signals
// sent to PID 1 (a shutdown arriving in those windows used to be lost).
func watchSignals() {
	sigs := make(chan os.Signal, 8)
	signal.Notify(sigs,
		syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT,
		syscall.SIGUSR1, syscall.SIGUSR2,
	)
	for s := range sigs {
		sig, ok := s.(syscall.Signal)
		if !ok {
			continue
		}
		if sig == syscall.SIGTERM || sig == syscall.SIGINT {
			stopping.Store(true)
			stopOnce.Do(func() { close(stopCh) })
		}
		// Negative pid targets the child's process group (Setsid).
		if pgid := childPGID.Load(); pgid > 0 {
			_ = syscall.Kill(-int(pgid), sig)
		}
	}
}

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
	go watchSignals()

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
	var svcs []*bgService
	netSvc, err := configureNetwork(cfg, overrides)
	if err != nil {
		logf("network configuration failed: %v", err)
	}
	if netSvc != nil {
		svcs = append(svcs, netSvc)
	}

	if cfg.SSH.Enabled {
		if sshdSvc := startSSHD(cfg.SSH); sshdSvc != nil {
			svcs = append(svcs, sshdSvc)
		}
	}

	if stopping.Load() {
		logf("shutdown requested during boot; powering off")
		poweroff(0)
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
		code := runChild(argv, env, cfg.WorkingDir, cred, svcs)
		if stopping.Load() {
			logf("shutdown requested; not restarting")
			poweroff(code)
		}
		if !shouldRestart(cfg.Restart, code, attempt) {
			poweroff(code)
		}
		delay := restartBackoff(cfg.Restart, attempt)
		logf("restarting workload in %s (attempt %d)", delay, attempt+1)
		select {
		case <-time.After(delay):
		case <-stopCh:
			logf("shutdown requested during backoff; not restarting")
			poweroff(code)
		}
		if stopping.Load() {
			logf("shutdown requested; not restarting")
			poweroff(code)
		}
	}
}

// runChild starts the workload, reaps all children (including orphaned
// grandchildren and background services), supervises the background
// services (sshd, udhcpc) with exponential backoff, and returns the
// workload's exit code. Signal forwarding happens in the process-wide
// handler installed by watchSignals, which targets childPGID.
func runChild(argv []string, env []string, dir string, cred *syscall.Credential, svcs []*bgService) int {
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
	childPGID.Store(int64(cmd.Process.Pid))
	defer childPGID.Store(0)

	for {
		retryServices(svcs)
		var ws syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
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
		if pid == 0 {
			// No child state changed; poll briefly so service retry
			// deadlines and shutdown signals are noticed promptly
			// without busy waiting.
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if pid == cmd.Process.Pid {
			code := exitCodeOf(ws)
			logf("workload exited (code %d)", code)
			return code
		}
		reapedService := false
		for _, svc := range svcs {
			if svc == nil || svc.cmd == nil || pid != svc.cmd.Process.Pid {
				continue
			}
			reapedService = true
			logf("%s exited unexpectedly", svc.name)
			svc.cmd = nil
			if !stopping.Load() {
				svc.failures++
				svc.nextRetry = time.Now().Add(serviceBackoff(svc.failures))
				logf("%s will restart in %s", svc.name, serviceBackoff(svc.failures))
			}
		}
		if reapedService {
			continue
		}
		// Any other pid is a background child or an orphaned grandchild
		// being reaped; keep waiting.
	}
}

// retryServices restarts background services that are down and whose
// backoff delay has elapsed. Failed starts back off exponentially (capped
// at 30s) instead of hot-looping or giving up permanently after one
// failure.
func retryServices(svcs []*bgService) {
	now := time.Now()
	for _, svc := range svcs {
		if svc == nil || svc.cmd != nil || svc.start == nil || now.Before(svc.nextRetry) {
			continue
		}
		c, err := svc.start()
		if err != nil {
			svc.failures++
			svc.nextRetry = now.Add(serviceBackoff(svc.failures))
			logf("%s restart failed: %v (next attempt in %s)", svc.name, err, serviceBackoff(svc.failures))
			continue
		}
		svc.cmd = c
		svc.failures = 0
		svc.nextRetry = time.Time{}
		logf("%s restarted (pid %d)", svc.name, c.Process.Pid)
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
	if err := cmd.Start(); err != nil {
		logf("shell start failed: %v", err)
		return
	}
	childPGID.Store(int64(cmd.Process.Pid))
	defer childPGID.Store(0)
	if err := cmd.Wait(); err != nil {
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

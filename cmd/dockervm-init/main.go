// Command dockervm-init is the static PID 1 injected into generated VM
// images. It mounts the basic filesystems, reads /dockervm/config.json,
// starts the image's entrypoint/cmd as a child process, forwards signals,
// reaps orphaned zombies, and powers the VM off when the workload exits.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/bkaOG/dockervm/internal/initconfig"
)

var version = "dev"

const defaultPath = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stdout, "dockervm-init: "+format+"\n", args...)
}

func mountAll() {
	mounts := []struct {
		source, target, fstype, data string
	}{
		{"proc", "/proc", "proc", ""},
		{"sysfs", "/sys", "sysfs", ""},
		{"devtmpfs", "/dev", "devtmpfs", "mode=0755"},
		{"tmpfs", "/tmp", "tmpfs", "mode=1777"},
	}
	for _, m := range mounts {
		if err := syscall.Mount(m.source, m.target, m.fstype, 0, m.data); err != nil && err != syscall.EBUSY {
			logf("mount %s on %s failed: %v", m.fstype, m.target, err)
		}
	}
}

func main() {
	if os.Getpid() != 1 {
		logf("warning: not running as PID 1 (pid=%d); continuing for testing", os.Getpid())
	}
	mountAll()

	cfg, err := initconfig.Load(initconfig.ConfigPath)
	if err != nil {
		logf("cannot load %s: %v", initconfig.ConfigPath, err)
		poweroff(1)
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

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = env
	if cfg.WorkingDir != "" {
		cmd.Dir = cfg.WorkingDir
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cfg.User != "" {
		cred, err := parseUser(cfg.User)
		if err != nil {
			logf("invalid user %q: %v", cfg.User, err)
			poweroff(1)
		}
		cmd.SysProcAttr.Credential = cred
	}

	if err := cmd.Start(); err != nil {
		logf("failed to start %v: %v", argv, err)
		poweroff(127)
	}
	logf("started %v (pid %d)", argv, cmd.Process.Pid)

	sigs := make(chan os.Signal, 8)
	signal.Notify(sigs,
		syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT,
		syscall.SIGUSR1, syscall.SIGUSR2,
	)
	go func() {
		for s := range sigs {
			if sig, ok := s.(syscall.Signal); ok {
				// Negative pid targets the child's process group (Setsid).
				_ = syscall.Kill(-cmd.Process.Pid, sig)
			}
		}
	}()

	exitCode := 1
	for {
		var ws syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &ws, 0, nil)
		if err == syscall.ECHILD {
			logf("no children left")
			break
		}
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			logf("wait4 failed: %v", err)
			break
		}
		if pid == cmd.Process.Pid {
			exitCode = exitCodeOf(ws)
			logf("workload exited (code %d)", exitCode)
			break
		}
		// Any other pid is an orphaned grandchild being reaped; keep waiting.
	}
	poweroff(exitCode)
}

func hasEnv(env []string, key string) bool {
	prefix := key + "="
	for _, e := range env {
		if strings.HasPrefix(e, prefix) {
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

// parseUser resolves "user", "user:group", "uid", or "uid:gid" to a
// credential. Names are looked up in /etc/passwd and /etc/group inside the
// VM image. Supplementary groups are not applied.
func parseUser(spec string) (*syscall.Credential, error) {
	parts := strings.SplitN(spec, ":", 2)
	uid, err := lookupID(parts[0], "/etc/passwd")
	if err != nil {
		return nil, err
	}
	gid := uid
	if len(parts) == 2 && parts[1] != "" {
		gid, err = lookupID(parts[1], "/etc/group")
		if err != nil {
			return nil, err
		}
	}
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}, nil
}

func lookupID(name, file string) (int, error) {
	if n, err := strconv.Atoi(name); err == nil {
		if n < 0 {
			return 0, fmt.Errorf("negative id %d", n)
		}
		return n, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return 0, fmt.Errorf("lookup %q: %w", name, err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) >= 3 && fields[0] == name {
			n, err := strconv.Atoi(fields[2])
			if err != nil {
				return 0, fmt.Errorf("lookup %q in %s: bad id %q", name, file, fields[2])
			}
			return n, nil
		}
	}
	return 0, fmt.Errorf("user or group %q not found in %s", name, file)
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

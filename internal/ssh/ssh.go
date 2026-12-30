// Package ssh installs an OpenSSH server into a VM image with post-quantum
// key exchange: the sshd binary (plus sshd-session on OpenSSH >= 10, where
// it was split out of the listener) and their shared-library closure, host
// keys generated at build time via ssh-keygen, a generated sshd_config with
// post-quantum KEX preferred, and authorized keys for root login.
//
// Post-quantum facts (openssh.org/pq.html): sntrup761x25519-sha512 exists
// since OpenSSH 9.0 (default since then); mlkem768x25519-sha256 was added in
// 9.9 and became the default in 10.0; 10.1 warns on non-PQ connections. The
// PQ protection covers key exchange only; authentication signatures remain
// classical. The generated config is version-aware: mlkem is only listed
// when the host sshd supports it (>= 9.9), and sshd-session is only required
// on >= 10.0.
package ssh

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/bkaOG/dockervm/internal/initconfig"
	"github.com/bkaOG/dockervm/internal/passwdutil"
	"github.com/bkaOG/dockervm/internal/runner"
)

const (
	// GuestSSHDPath is where sshd lives inside the VM.
	GuestSSHDPath = "/usr/sbin/sshd"
	// GuestConfigPath is where the generated sshd_config lives inside the VM.
	GuestConfigPath = "/etc/ssh/sshd_config"
	// GuestHostKeyDir is where host keys live inside the VM.
	GuestHostKeyDir = "/etc/ssh"
	// GuestAuthorizedKeys is where root's authorized keys live inside the VM.
	GuestAuthorizedKeys = "/root/.ssh/authorized_keys"

	// minMajorVersion is the minimum OpenSSH major version with any
	// post-quantum key exchange (sntrup761x25519-sha512, since 9.0).
	minMajorVersion = 9
	// mlkemMinorVersion is the minimum minor version on major 9 with
	// mlkem768x25519-sha256 (added in 9.9, default since 10.0).
	mlkemMinorVersion = 9
	// sessionMajorVersion is the minimum major version where sshd-session
	// was split out of the sshd listener (10.0).
	sessionMajorVersion = 10
)

// PQKexAlgorithms lists the key exchange algorithms written into
// sshd_config for hosts with mlkem768x25519-sha256 support (>= 9.9):
// post-quantum hybrids first, classical as fallback.
const PQKexAlgorithms = "mlkem768x25519-sha256,sntrup761x25519-sha512@openssh.com,curve25519-sha256,curve25519-sha256@libssh.org"

// PQKexAlgorithmsLegacy lists the algorithms for OpenSSH 9.0–9.8, which
// have sntrup761 but not mlkem768.
const PQKexAlgorithmsLegacy = "sntrup761x25519-sha512@openssh.com,curve25519-sha256,curve25519-sha256@libssh.org"

// KexAlgorithms returns the KexAlgorithms value appropriate for the given
// OpenSSH version: mlkem768 is only listed when the host sshd supports it
// (>= 9.9), because sshd rejects unknown algorithm names at startup.
func KexAlgorithms(major, minor int) string {
	if major > 9 || (major == 9 && minor >= mlkemMinorVersion) || major >= sessionMajorVersion {
		return PQKexAlgorithms
	}
	return PQKexAlgorithmsLegacy
}

// NeedsSession reports whether this OpenSSH version has the sshd-session
// binary split out of the listener (>= 10.0).
func NeedsSession(major int) bool {
	return major >= sessionMajorVersion
}

// FindSSHD locates the sshd binary on the build host. Unlike dropbear, sshd
// may be dynamically linked; its library closure is copied into the image.
func FindSSHD(explicit string) (string, error) {
	if explicit != "" {
		if st, err := os.Stat(explicit); err != nil || !st.Mode().IsRegular() {
			return "", fmt.Errorf("sshd not found at %s", explicit)
		}
		return explicit, nil
	}
	for _, c := range []string{
		"/usr/sbin/sshd",
		"/sbin/sshd",
		"/usr/local/sbin/sshd",
	} {
		if st, err := os.Stat(c); err == nil && st.Mode().IsRegular() {
			return c, nil
		}
	}
	return "", fmt.Errorf("sshd not found; install openssh-server or pass --sshd")
}

// FindSSHDSession locates the sshd-session binary (split from sshd in
// OpenSSH 10). An explicit path wins; otherwise the sshd binary's directory
// and common libexec locations are searched.
func FindSSHDSession(explicit, sshdPath string) (string, error) {
	if explicit != "" {
		if st, err := os.Stat(explicit); err != nil || !st.Mode().IsRegular() {
			return "", fmt.Errorf("sshd-session not found at %s", explicit)
		}
		return explicit, nil
	}
	candidates := []string{
		filepath.Join(filepath.Dir(sshdPath), "sshd-session"),
		"/usr/lib/openssh/sshd-session",
		"/usr/libexec/sshd-session",
		"/usr/lib/ssh/sshd-session",
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && st.Mode().IsRegular() {
			return c, nil
		}
	}
	return "", fmt.Errorf("sshd-session not found near %s or in common libexec paths; OpenSSH >= 10 needs it — pass --sshd-session", sshdPath)
}

// FindKeygen locates the ssh-keygen binary used on the build host to
// generate host keys.
func FindKeygen(explicit string) (string, error) {
	if explicit != "" {
		if st, err := os.Stat(explicit); err != nil || !st.Mode().IsRegular() {
			return "", fmt.Errorf("ssh-keygen not found at %s", explicit)
		}
		return explicit, nil
	}
	for _, c := range []string{
		"/usr/bin/ssh-keygen",
		"/bin/ssh-keygen",
		"/usr/local/bin/ssh-keygen",
	} {
		if st, err := os.Stat(c); err == nil && st.Mode().IsRegular() {
			return c, nil
		}
	}
	return "", fmt.Errorf("ssh-keygen not found; install openssh-client or pass --ssh-keygen")
}

// VersionCommand builds the command used to detect the OpenSSH version.
// Output is captured via the shell because some sshd versions print the
// version to stderr.
func VersionCommand(sshdPath string) runner.Command {
	return runner.Command{
		Name: "sh",
		Args: []string{"-c", "'" + strings.ReplaceAll(sshdPath, "'", "'\\''") + "' -V 2>&1"},
	}
}

var versionRE = regexp.MustCompile(`OpenSSH_(\d+)(?:\.(\d+))?`)

// ParseVersion extracts the OpenSSH major/minor version from `ssh -V` or
// `sshd -V` output, e.g. "OpenSSH_10.0p2 Debian-1" → (10, 0).
func ParseVersion(output string) (major, minor int, err error) {
	m := versionRE.FindStringSubmatch(output)
	if m == nil {
		return 0, 0, fmt.Errorf("no OpenSSH version found in %q", strings.TrimSpace(output))
	}
	major, err = strconv.Atoi(m[1])
	if err != nil {
		return 0, 0, err
	}
	if m[2] != "" {
		minor, _ = strconv.Atoi(m[2])
	}
	return major, minor, nil
}

// CheckVersion runs sshd -V and verifies the OpenSSH version supports
// post-quantum key exchange (>= 9.0). Returns the parsed major/minor version.
func CheckVersion(ctx context.Context, r runner.Runner, sshdPath string) (major, minor int, err error) {
	out, err := r.Output(ctx, VersionCommand(sshdPath))
	if err != nil {
		return 0, 0, fmt.Errorf("detect OpenSSH version: %w", err)
	}
	major, minor, err = ParseVersion(string(out))
	if err != nil {
		return 0, 0, fmt.Errorf("detect OpenSSH version of %s: %w", sshdPath, err)
	}
	if major < minMajorVersion {
		return 0, 0, fmt.Errorf("OpenSSH %d.%d at %s is too old for post-quantum key exchange: need >= %d.0 (sntrup761x25519-sha512; mlkem768x25519-sha256 needs >= 9.9)",
			major, minor, sshdPath, minMajorVersion)
	}
	return major, minor, nil
}

// LDDCommand builds the ldd invocation for a binary.
func LDDCommand(binaryPath string) runner.Command {
	return runner.Command{Name: "ldd", Args: []string{binaryPath}}
}

// ParseLDD extracts the resolved library paths from ldd output. The
// linux-vdso entry is skipped; "not found" entries produce an error.
func ParseLDD(output string) ([]string, error) {
	var libs []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.Contains(line, "not a dynamic executable") || strings.Contains(line, "statically linked") {
			return nil, nil // static binary: no libraries needed
		}
		if strings.Contains(line, "not found") {
			return nil, fmt.Errorf("ldd: unresolved dependency: %s", line)
		}
		if strings.HasPrefix(line, "linux-vdso") {
			continue
		}
		var path string
		if idx := strings.Index(line, "=>"); idx >= 0 {
			fields := strings.Fields(line[idx+2:])
			if len(fields) > 0 {
				path = fields[0]
			}
		} else if strings.HasPrefix(line, "/") {
			path = strings.Fields(line)[0]
		}
		if path != "" {
			libs = append(libs, path)
		}
	}
	return libs, nil
}

// LibraryClosure returns the shared-library paths a binary needs, per ldd.
func LibraryClosure(ctx context.Context, r runner.Runner, binaryPath string) ([]string, error) {
	out, err := r.Output(ctx, LDDCommand(binaryPath))
	if err != nil {
		return nil, fmt.Errorf("ldd %s: %w", binaryPath, err)
	}
	return ParseLDD(string(out))
}

// KeygenCommand builds the ssh-keygen invocation for one host key.
func KeygenCommand(keygenPath, keyType string, bits int, outPath string) runner.Command {
	args := []string{"-q", "-t", keyType, "-N", "", "-f", outPath}
	if bits > 0 {
		args = []string{"-q", "-t", keyType, "-b", strconv.Itoa(bits), "-N", "", "-f", outPath}
	}
	return runner.Command{Name: keygenPath, Args: args}
}

// Config renders the sshd_config written into the image. Post-quantum
// hybrid key exchange is preferred (version-aware: mlkem768 only when the
// host sshd supports it); password auth and root login follow the build
// configuration.
func Config(cfg initconfig.SSHConfig, major, minor int) string {
	port := cfg.Port
	if port <= 0 {
		port = 22
	}
	permitRoot := "prohibit-password"
	passwordAuth := "no"
	if cfg.PasswordAuth {
		permitRoot = "yes"
		passwordAuth = "yes"
	}
	return fmt.Sprintf(`# Generated by dockervm. Post-quantum hybrid key exchange is preferred.
Port %d
AddressFamily any
ListenAddress 0.0.0.0
ListenAddress ::
HostKey /etc/ssh/ssh_host_ed25519_key
HostKey /etc/ssh/ssh_host_rsa_key
KexAlgorithms %s
PermitRootLogin %s
PasswordAuthentication %s
PubkeyAuthentication yes
UsePAM no
PidFile /run/sshd.pid
PrintMotd no
AcceptEnv LANG LC_*
Subsystem sftp internal-sftp
`, port, KexAlgorithms(major, minor), permitRoot, passwordAuth)
}

// InjectOptions configures one SSH installation.
type InjectOptions struct {
	SSHDPath        string
	SSHDSessionPath string // empty when the host OpenSSH < 10 has no sshd-session
	KeygenPath      string
	Major           int
	Minor           int
	Config          initconfig.SSHConfig
	AuthorizedKeys  []string
}

// Installer injects OpenSSH into a rootfs.
type Installer struct {
	R runner.Runner
}

// Inject installs sshd (+ sshd-session) and their library closure, generates
// ed25519 and RSA host keys, writes sshd_config with post-quantum key
// exchange, ensures the sshd privilege-separation user exists, and writes
// root's authorized_keys when provided.
func (i *Installer) Inject(ctx context.Context, rootfs string, opts InjectOptions) error {
	// Binaries, preserving their absolute paths so sshd can re-exec
	// sshd-session and the dynamic loader finds everything. Ordered for
	// deterministic command sequences. The session binary is skipped when
	// the host OpenSSH predates the 10.0 split (empty path).
	binaries := []struct{ src, dst string }{
		{opts.SSHDPath, GuestSSHDPath},
	}
	if opts.SSHDSessionPath != "" {
		binaries = append(binaries, struct{ src, dst string }{opts.SSHDSessionPath, ""})
	}
	for _, b := range binaries {
		dst := b.dst
		if dst == "" {
			dst = b.src
		}
		if err := copyInto(rootfs, b.src, dst); err != nil {
			return err
		}
		libs, err := LibraryClosure(ctx, i.R, b.src)
		if err != nil {
			return err
		}
		for _, lib := range libs {
			if err := copyInto(rootfs, lib, lib); err != nil {
				return fmt.Errorf("copy library %s: %w", lib, err)
			}
		}
	}

	// Host keys, generated on the build host.
	keyDir := filepath.Join(rootfs, GuestHostKeyDir)
	if err := os.MkdirAll(keyDir, 0o755); err != nil {
		return err
	}
	for _, k := range []struct {
		keyType string
		bits    int
		name    string
	}{
		{"ed25519", 0, "ssh_host_ed25519_key"},
		{"rsa", 3072, "ssh_host_rsa_key"},
	} {
		keyPath := filepath.Join(keyDir, k.name)
		if err := i.R.Run(ctx, KeygenCommand(opts.KeygenPath, k.keyType, k.bits, keyPath), nil); err != nil {
			return fmt.Errorf("generate %s host key: %w", k.keyType, err)
		}
	}

	// Server config with post-quantum key exchange (version-aware).
	if err := os.WriteFile(filepath.Join(rootfs, GuestConfigPath), []byte(Config(opts.Config, opts.Major, opts.Minor)), 0o644); err != nil {
		return fmt.Errorf("write sshd_config: %w", err)
	}

	// Privilege-separation user (mandatory since OpenSSH 7.5). The privsep
	// directory itself is created at boot by dockervm-init (/run is tmpfs).
	if err := passwdutil.EnsureUser(rootfs, "sshd", "x", "110", "65534", "", "/run/sshd", "/bin/false"); err != nil {
		return err
	}

	if len(opts.AuthorizedKeys) > 0 {
		sshDir := filepath.Join(rootfs, "root", ".ssh")
		if err := os.MkdirAll(sshDir, 0o700); err != nil {
			return err
		}
		content := strings.Join(opts.AuthorizedKeys, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(sshDir, "authorized_keys"), []byte(content), 0o600); err != nil {
			return fmt.Errorf("write authorized_keys: %w", err)
		}
	}
	return nil
}

// copyInto copies the host file src to dst inside the rootfs, streaming the
// content and preserving the permission bits.
func copyInto(rootfs, src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("read %s: %w", src, err)
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	target := filepath.Join(rootfs, dst)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, st.Mode().Perm())
	if err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return fmt.Errorf("write %s: %w", target, err)
	}
	return out.Close()
}

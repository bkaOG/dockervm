// Package rootpw sets the root password inside a VM image by writing a
// SHA-512-crypt hash into /etc/shadow. The plaintext password is never
// written to disk; hashing happens on the build host via openssl.
package rootpw

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/bkaOG/dockervm/internal/passwdutil"
	"github.com/bkaOG/dockervm/internal/runner"
)

// Setter sets root passwords in a rootfs.
type Setter struct {
	R runner.Runner
	// OpenSSLPath is the openssl binary used for hashing; empty = lookup in
	// PATH.
	OpenSSLPath string
}

// HashCommand returns the command used to hash a password read from stdin.
func HashCommand(opensslPath string) runner.Command {
	return runner.Command{
		Name:  opensslPath,
		Args:  []string{"passwd", "-6", "-stdin"},
		Stdin: []byte("password\n"),
	}
}

// Set hashes password with `openssl passwd -6` (SHA-512 crypt, password read
// from stdin so it never appears in process arguments) and writes the hash
// into <rootfs>/etc/shadow. A root entry in /etc/passwd is created when
// missing, with /bin/sh as the shell (provided by busybox).
func (s *Setter) Set(ctx context.Context, rootfs, password string) error {
	if password == "" {
		return fmt.Errorf("empty password")
	}
	openssl := s.OpenSSLPath
	if openssl == "" {
		p, err := exec.LookPath("openssl")
		if err != nil {
			return fmt.Errorf("openssl not found in PATH; needed to hash the root password")
		}
		openssl = p
	}
	cmd := HashCommand(openssl)
	cmd.Stdin = []byte(password + "\n")
	out, err := s.R.Output(ctx, cmd)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	hash := strings.TrimSpace(string(out))
	if !strings.HasPrefix(hash, "$6$") {
		return fmt.Errorf("unexpected openssl passwd output %q", hash)
	}

	if err := passwdutil.EnsureUser(rootfs, "root", "x", "0", "0", "root", "/root", "/bin/sh"); err != nil {
		return err
	}
	return passwdutil.SetShadowHash(rootfs, "root", hash)
}

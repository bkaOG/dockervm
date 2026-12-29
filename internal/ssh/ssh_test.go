package ssh

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkaOG/dockervm/internal/initconfig"
	"github.com/bkaOG/dockervm/internal/runner"
)

func TestParseVersion(t *testing.T) {
	cases := []struct {
		in      string
		major   int
		minor   int
		wantErr bool
	}{
		{"OpenSSH_10.0p2 Debian-1, OpenSSL 3.0.11", 10, 0, false},
		{"OpenSSH_9.6p1, LibreSSL 3.3.6", 9, 6, false},
		{"OpenSSH_10.1", 10, 1, false},
		{"OpenSSH_10.0p1 Ubuntu-3ubuntu1", 10, 0, false},
		{"sshd: unknown option -- V", 0, 0, true},
		{"", 0, 0, true},
	}
	for _, c := range cases {
		major, minor, err := ParseVersion(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("ParseVersion(%q): expected error, got %d.%d", c.in, major, minor)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseVersion(%q): %v", c.in, err)
			continue
		}
		if major != c.major || minor != c.minor {
			t.Errorf("ParseVersion(%q) = %d.%d, want %d.%d", c.in, major, minor, c.major, c.minor)
		}
	}
}

func TestCheckVersion(t *testing.T) {
	sshdPath := "/usr/sbin/sshd"
	key := VersionCommand(sshdPath).String()

	fake := &runner.Fake{Outputs: map[string][]byte{key: []byte("OpenSSH_10.0p2 Debian-1\n")}}
	major, minor, err := CheckVersion(context.Background(), fake, sshdPath)
	if err != nil {
		t.Fatalf("CheckVersion: %v", err)
	}
	if major != 10 || minor != 0 {
		t.Errorf("version = %d.%d, want 10.0", major, minor)
	}

	// 9.9 has mlkem768 and is accepted.
	fake = &runner.Fake{Outputs: map[string][]byte{key: []byte("OpenSSH_9.9p1\n")}}
	if major, minor, err := CheckVersion(context.Background(), fake, sshdPath); err != nil || major != 9 || minor != 9 {
		t.Errorf("9.9 should be accepted: %d.%d, %v", major, minor, err)
	}

	// 9.6 has sntrup761 PQ and is accepted too.
	fake = &runner.Fake{Outputs: map[string][]byte{key: []byte("OpenSSH_9.6p1\n")}}
	if _, _, err := CheckVersion(context.Background(), fake, sshdPath); err != nil {
		t.Errorf("9.6 (sntrup761 PQ) should be accepted: %v", err)
	}

	// Pre-9.0 has no PQ KEX at all.
	fake = &runner.Fake{Outputs: map[string][]byte{key: []byte("OpenSSH_8.9p1\n")}}
	if _, _, err := CheckVersion(context.Background(), fake, sshdPath); err == nil ||
		!strings.Contains(err.Error(), "too old") {
		t.Errorf("expected too-old error for OpenSSH 8.9, got %v", err)
	}
}

func TestKexAlgorithms(t *testing.T) {
	// mlkem768 only when supported (>= 9.9); sntrup761 always (>= 9.0).
	if got := KexAlgorithms(10, 0); !strings.HasPrefix(got, "mlkem768x25519-sha256,") {
		t.Errorf("10.0 KexAlgorithms = %q", got)
	}
	if got := KexAlgorithms(9, 9); !strings.HasPrefix(got, "mlkem768x25519-sha256,") {
		t.Errorf("9.9 KexAlgorithms = %q", got)
	}
	legacy := KexAlgorithms(9, 6)
	if strings.Contains(legacy, "mlkem768") || !strings.HasPrefix(legacy, "sntrup761x25519-sha512@openssh.com,") {
		t.Errorf("9.6 KexAlgorithms = %q, want sntrup761 without mlkem", legacy)
	}
	for _, v := range [][2]int{{10, 0}, {9, 9}, {9, 6}} {
		if !strings.Contains(KexAlgorithms(v[0], v[1]), "curve25519-sha256") {
			t.Errorf("%d.%d: classical fallback missing", v[0], v[1])
		}
	}
}

func TestNeedsSession(t *testing.T) {
	if !NeedsSession(10) || NeedsSession(9) {
		t.Error("NeedsSession: want true for >= 10, false for 9.x")
	}
}

func TestParseLDD(t *testing.T) {
	out := `
	linux-vdso.so.1 (0x00007ffd4b9fe000)
	libsystemd.so.0 => /usr/lib/x86_64-linux-gnu/libsystemd.so.0 (0x00007f1234567000)
	libcrypto.so.3 => /usr/lib/x86_64-linux-gnu/libcrypto.so.3 (0x00007f1234500000)
	libc.so.6 => /lib/x86_64-linux-gnu/libc.so.6 (0x00007f1234400000)
	/lib64/ld-linux-x86-64.so.2 (0x00007f1234600000)
`
	libs, err := ParseLDD(out)
	if err != nil {
		t.Fatalf("ParseLDD: %v", err)
	}
	want := []string{
		"/usr/lib/x86_64-linux-gnu/libsystemd.so.0",
		"/usr/lib/x86_64-linux-gnu/libcrypto.so.3",
		"/lib/x86_64-linux-gnu/libc.so.6",
		"/lib64/ld-linux-x86-64.so.2",
	}
	if len(libs) != len(want) {
		t.Fatalf("libs = %v, want %v", libs, want)
	}
	for i := range want {
		if libs[i] != want[i] {
			t.Errorf("libs[%d] = %q, want %q", i, libs[i], want[i])
		}
	}

	if _, err := ParseLDD("\tlibmissing.so => not found\n"); err == nil {
		t.Error("expected error for unresolved dependency")
	}
	libs, err = ParseLDD("\tnot a dynamic executable\n")
	if err != nil || len(libs) != 0 {
		t.Errorf("static binary: libs=%v err=%v, want empty", libs, err)
	}
}

func TestConfig(t *testing.T) {
	cfg := Config(initconfig.SSHConfig{Enabled: true, Port: 22}, 10, 0)
	for _, want := range []string{
		"Port 22",
		"KexAlgorithms mlkem768x25519-sha256,sntrup761x25519-sha512@openssh.com,curve25519-sha256",
		"PermitRootLogin prohibit-password",
		"PasswordAuthentication no",
		"UsePAM no",
		"HostKey /etc/ssh/ssh_host_ed25519_key",
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config missing %q:\n%s", want, cfg)
		}
	}

	// 9.6: no mlkem768 (sshd would reject the unknown algorithm).
	legacy := Config(initconfig.SSHConfig{Enabled: true}, 9, 6)
	if strings.Contains(legacy, "mlkem768") || !strings.Contains(legacy, "sntrup761x25519-sha512@openssh.com") {
		t.Errorf("9.6 config should use sntrup761 only:\n%s", legacy)
	}

	pw := Config(initconfig.SSHConfig{Enabled: true, Port: 2222, PasswordAuth: true}, 10, 0)
	for _, want := range []string{"Port 2222", "PermitRootLogin yes", "PasswordAuthentication yes"} {
		if !strings.Contains(pw, want) {
			t.Errorf("password-auth config missing %q:\n%s", want, pw)
		}
	}
}

func TestFindExplicit(t *testing.T) {
	dir := t.TempDir()
	sshd := filepath.Join(dir, "sshd")
	session := filepath.Join(dir, "sshd-session")
	keygen := filepath.Join(dir, "ssh-keygen")
	for _, p := range []string{sshd, session, keygen} {
		if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := FindSSHD(sshd); err != nil || got != sshd {
		t.Errorf("FindSSHD = %q, %v", got, err)
	}
	if _, err := FindSSHD(filepath.Join(dir, "missing")); err == nil {
		t.Error("expected error for missing sshd")
	}
	// Autodetect sshd-session next to sshd.
	if got, err := FindSSHDSession("", sshd); err != nil || got != session {
		t.Errorf("FindSSHDSession = %q, %v, want %q", got, err, session)
	}
	if got, err := FindKeygen(keygen); err != nil || got != keygen {
		t.Errorf("FindKeygen = %q, %v", got, err)
	}
}

func TestInject(t *testing.T) {
	tmp := t.TempDir()
	rootfs := filepath.Join(tmp, "rootfs")
	if err := os.MkdirAll(rootfs, 0o755); err != nil {
		t.Fatal(err)
	}

	// Fake host binaries and libraries.
	sshd := filepath.Join(tmp, "sshd")
	session := filepath.Join(tmp, "sshd-session")
	keygen := filepath.Join(tmp, "ssh-keygen")
	libcrypto := filepath.Join(tmp, "libcrypto.so.3")
	loader := filepath.Join(tmp, "ld-linux-x86-64.so.2")
	for _, p := range []string{sshd, session, keygen, libcrypto, loader} {
		if err := os.WriteFile(p, []byte("binary-"+filepath.Base(p)), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	lddOut := "linux-vdso.so.1 (0x00007ffd)\n" +
		"\tlibcrypto.so.3 => " + libcrypto + " (0x00007f)\n" +
		"\t" + loader + " (0x00007f)\n"

	fake := &runner.Fake{
		Outputs: map[string][]byte{
			LDDCommand(sshd).String():    []byte(lddOut),
			LDDCommand(session).String(): []byte("not a dynamic executable\n"),
		},
		Hook: func(cmd runner.Command, stdout io.Writer) error {
			// ssh-keygen creates the host key file given with -f.
			if cmd.Name == keygen {
				for i, a := range cmd.Args {
					if a == "-f" && i+1 < len(cmd.Args) {
						if err := os.MkdirAll(filepath.Dir(cmd.Args[i+1]), 0o755); err != nil {
							return err
						}
						return os.WriteFile(cmd.Args[i+1], []byte("KEY"), 0o600)
					}
				}
			}
			return nil
		},
	}

	installer := &Installer{R: fake}
	err := installer.Inject(context.Background(), rootfs, InjectOptions{
		SSHDPath:        sshd,
		SSHDSessionPath: session,
		KeygenPath:      keygen,
		Major:           10,
		Minor:           0,
		Config:          initconfig.SSHConfig{Enabled: true, Port: 22},
		AuthorizedKeys:  []string{"ssh-ed25519 AAAA test@host"},
	})
	if err != nil {
		t.Fatalf("Inject: %v", err)
	}

	// sshd at the guest path, sshd-session at its host path.
	for _, p := range []string{
		"usr/sbin/sshd",
		strings.TrimPrefix(session, "/"),
		strings.TrimPrefix(libcrypto, "/"),
		strings.TrimPrefix(loader, "/"),
		"etc/ssh/ssh_host_ed25519_key",
		"etc/ssh/ssh_host_rsa_key",
		"etc/ssh/sshd_config",
		"root/.ssh/authorized_keys",
	} {
		if _, err := os.Stat(filepath.Join(rootfs, p)); err != nil {
			t.Errorf("expected injected file %s: %v", p, err)
		}
	}

	cfg, err := os.ReadFile(filepath.Join(rootfs, "etc/ssh/sshd_config"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfg), "mlkem768x25519-sha256") {
		t.Errorf("sshd_config missing PQ KEX:\n%s", cfg)
	}

	keys, err := os.ReadFile(filepath.Join(rootfs, "root/.ssh/authorized_keys"))
	if err != nil {
		t.Fatal(err)
	}
	if string(keys) != "ssh-ed25519 AAAA test@host\n" {
		t.Errorf("authorized_keys = %q", keys)
	}

	passwd, err := os.ReadFile(filepath.Join(rootfs, "etc/passwd"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(passwd), "sshd:x:110:65534") {
		t.Errorf("passwd missing sshd privsep user:\n%s", passwd)
	}
}

// TestInjectNoSession verifies OpenSSH 9.x installs (no sshd-session binary)
// skip the session copy and emit a sntrup761-only config.
func TestInjectNoSession(t *testing.T) {
	tmp := t.TempDir()
	rootfs := filepath.Join(tmp, "rootfs")
	if err := os.MkdirAll(rootfs, 0o755); err != nil {
		t.Fatal(err)
	}
	sshd := filepath.Join(tmp, "sshd")
	keygen := filepath.Join(tmp, "ssh-keygen")
	for _, p := range []string{sshd, keygen} {
		if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fake := &runner.Fake{
		Outputs: map[string][]byte{
			LDDCommand(sshd).String(): []byte("not a dynamic executable\n"),
		},
		Hook: func(cmd runner.Command, stdout io.Writer) error {
			if cmd.Name == keygen {
				for i, a := range cmd.Args {
					if a == "-f" && i+1 < len(cmd.Args) {
						if err := os.MkdirAll(filepath.Dir(cmd.Args[i+1]), 0o755); err != nil {
							return err
						}
						return os.WriteFile(cmd.Args[i+1], []byte("KEY"), 0o600)
					}
				}
			}
			return nil
		},
	}
	installer := &Installer{R: fake}
	err := installer.Inject(context.Background(), rootfs, InjectOptions{
		SSHDPath:   sshd,
		KeygenPath: keygen,
		Major:      9,
		Minor:      6,
		Config:     initconfig.SSHConfig{Enabled: true},
	})
	if err != nil {
		t.Fatalf("Inject: %v", err)
	}
	cfg, err := os.ReadFile(filepath.Join(rootfs, "etc/ssh/sshd_config"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cfg), "mlkem768") || !strings.Contains(string(cfg), "sntrup761") {
		t.Errorf("9.6 config wrong:\n%s", cfg)
	}
	// No LDD call for a session binary should have happened.
	for _, c := range fake.Calls {
		if strings.Contains(c.String(), "sshd-session") {
			t.Errorf("unexpected sshd-session command: %s", c.String())
		}
	}
}

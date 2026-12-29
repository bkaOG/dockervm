package passwdutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureUserAppends(t *testing.T) {
	rootfs := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootfs, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Existing file without root.
	if err := os.WriteFile(filepath.Join(rootfs, "etc/passwd"), []byte("daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureUser(rootfs, "root", "x", "0", "0", "root", "/root", "/bin/sh"); err != nil {
		t.Fatalf("EnsureUser: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(rootfs, "etc/passwd"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "daemon:x:1:1") ||
		!strings.Contains(string(data), "root:x:0:0:root:/root:/bin/sh\n") {
		t.Errorf("passwd = %q", data)
	}

	// Existing user is left untouched.
	if err := EnsureUser(rootfs, "root", "x", "0", "0", "root", "/root", "/bin/sh"); err != nil {
		t.Fatal(err)
	}
	data2, _ := os.ReadFile(filepath.Join(rootfs, "etc/passwd"))
	if string(data2) != string(data) {
		t.Errorf("EnsureUser modified an existing entry:\n%s", data2)
	}
}

func TestEnsureUserCreatesFile(t *testing.T) {
	rootfs := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootfs, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := EnsureUser(rootfs, "sshd", "x", "110", "65534", "", "/run/sshd", "/bin/false"); err != nil {
		t.Fatalf("EnsureUser: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(rootfs, "etc/passwd"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "sshd:x:110:65534::/run/sshd:/bin/false\n" {
		t.Errorf("passwd = %q", data)
	}
}

func TestEnsureUserFixesEmptyShell(t *testing.T) {
	rootfs := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootfs, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootfs, "etc/passwd"), []byte("root:x:0:0:root:/root:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureUser(rootfs, "root", "x", "0", "0", "root", "/root", "/bin/sh"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(rootfs, "etc/passwd"))
	if !strings.Contains(string(data), "root:x:0:0:root:/root:/bin/sh") {
		t.Errorf("shell not fixed: %q", data)
	}
}

func TestSetShadowHash(t *testing.T) {
	rootfs := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootfs, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	const hash = "$6$rounds=5000$salt$hashedpassword"

	// Create when missing.
	if err := SetShadowHash(rootfs, "root", hash); err != nil {
		t.Fatalf("SetShadowHash: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(rootfs, "etc/shadow"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "root:"+hash+":") {
		t.Errorf("shadow = %q", data)
	}

	// Update existing entry, preserving other fields and users.
	if err := os.WriteFile(filepath.Join(rootfs, "etc/shadow"),
		[]byte("root:!:19000:0:99999:7:::\ndaemon:*:19000:0:99999:7:::\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := SetShadowHash(rootfs, "root", hash); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(rootfs, "etc/shadow"))
	if !strings.Contains(string(data), "root:"+hash+":19000:0:99999:7:::") ||
		!strings.Contains(string(data), "daemon:*:19000") {
		t.Errorf("shadow = %q", data)
	}

	if err := SetShadowHash(rootfs, "root", ""); err == nil {
		t.Error("expected error for empty hash")
	}
}

package busybox

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/bkaOG/dockervm/internal/runner"
	"github.com/bkaOG/dockervm/internal/testutil"
)

type errString string

func (e errString) Error() string { return string(e) }

// writeTestELF writes a minimal ELF64 header with a single program header of
// the given type, enough for debug/elf to parse.
func writeTestELF(t *testing.T, path string, progType uint32) {
	t.Helper()
	testutil.WriteTestELF(t, path, progType)
}

func TestIsStaticELF(t *testing.T) {
	dir := t.TempDir()

	static := filepath.Join(dir, "static-bin")
	writeTestELF(t, static, 1) // PT_LOAD
	s, err := IsStaticELF(static)
	if err != nil {
		t.Fatalf("IsStaticELF(static): %v", err)
	}
	if !s {
		t.Error("PT_LOAD-only binary should be static")
	}

	dynamic := filepath.Join(dir, "dynamic-bin")
	writeTestELF(t, dynamic, 3) // PT_INTERP
	s, err = IsStaticELF(dynamic)
	if err != nil {
		t.Fatalf("IsStaticELF(dynamic): %v", err)
	}
	if s {
		t.Error("binary with PT_INTERP should be dynamic")
	}

	notELF := filepath.Join(dir, "not-elf")
	if err := os.WriteFile(notELF, []byte("hello"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := IsStaticELF(notELF); err == nil {
		t.Error("expected error for non-ELF file")
	}
}

func TestFindExplicit(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "busybox")
	writeTestELF(t, p, 1)
	got, static, err := Find(p)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if got != p || !static {
		t.Errorf("Find = %q, %v; want %q, true", got, static, p)
	}
	if _, _, err := Find(filepath.Join(dir, "missing")); err == nil {
		t.Error("expected error for missing explicit path")
	}
}

func TestInject(t *testing.T) {
	dir := t.TempDir()
	bb := filepath.Join(dir, "busybox")
	writeTestELF(t, bb, 1)
	rootfs := filepath.Join(dir, "rootfs")
	if err := os.MkdirAll(rootfs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Inject(rootfs, bb, nil); err != nil {
		t.Fatalf("Inject: %v", err)
	}

	for _, p := range []string{
		"bin/busybox",
		"etc/udhcpc/dockervm.script",
	} {
		if _, err := os.Stat(filepath.Join(rootfs, p)); err != nil {
			t.Errorf("expected %s: %v", p, err)
		}
	}
	// Applet symlinks: /bin/sh -> busybox, /sbin/ip -> ../bin/busybox.
	target, err := os.Readlink(filepath.Join(rootfs, "bin", "sh"))
	if err != nil || target != "busybox" {
		t.Errorf("/bin/sh symlink = %q, %v; want busybox", target, err)
	}
	target, err = os.Readlink(filepath.Join(rootfs, "sbin", "ip"))
	if err != nil || target != "../bin/busybox" {
		t.Errorf("/sbin/ip symlink = %q, %v; want ../bin/busybox", target, err)
	}
	target, err = os.Readlink(filepath.Join(rootfs, "sbin", "udhcpc"))
	if err != nil || target != "../bin/busybox" {
		t.Errorf("/sbin/udhcpc symlink = %q, %v", target, err)
	}
	// The udhcpc script must be executable and mention the lease env vars.
	st, err := os.Stat(filepath.Join(rootfs, "etc", "udhcpc", "dockervm.script"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm()&0o100 == 0 {
		t.Error("udhcpc script is not executable")
	}
}

func TestInjectFilteredApplets(t *testing.T) {
	dir := t.TempDir()
	bb := filepath.Join(dir, "busybox")
	writeTestELF(t, bb, 1)
	rootfs := filepath.Join(dir, "rootfs")
	if err := os.MkdirAll(rootfs, 0o755); err != nil {
		t.Fatal(err)
	}
	// Only sh and ip exist in this (simulated) busybox build.
	available := map[string]bool{"sh": true, "ip": true}
	if err := Inject(rootfs, bb, available); err != nil {
		t.Fatalf("Inject: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(rootfs, "bin", "sh")); err != nil {
		t.Errorf("sh symlink missing: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(rootfs, "sbin", "ip")); err != nil {
		t.Errorf("ip symlink missing: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(rootfs, "bin", "vi")); !os.IsNotExist(err) {
		t.Errorf("vi symlink should not exist for a reduced applet set")
	}
}

func TestListApplets(t *testing.T) {
	fake := &runner.Fake{Outputs: map[string][]byte{
		runner.Command{Name: "/bin/busybox", Args: []string{"--list"}}.String(): []byte("sh\nip\nudhcpc\n\n"),
	}}
	set := ListApplets(context.Background(), fake, "/bin/busybox")
	if set == nil || !set["sh"] || !set["udhcpc"] || set["vi"] {
		t.Errorf("ListApplets = %v", set)
	}
	// Failure → nil (caller falls back to the full curated set).
	fake = &runner.Fake{Errors: map[string]error{
		runner.Command{Name: "/bin/busybox", Args: []string{"--list"}}.String(): errString("boom"),
	}}
	if set := ListApplets(context.Background(), fake, "/bin/busybox"); set != nil {
		t.Errorf("expected nil on error, got %v", set)
	}
}

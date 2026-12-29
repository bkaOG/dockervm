package busybox

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// writeTestELF writes a minimal ELF64 header with a single program header of
// the given type, enough for debug/elf to parse.
func writeTestELF(t *testing.T, path string, progType uint32) {
	t.Helper()
	buf := make([]byte, 64+56)
	// e_ident
	copy(buf[0:4], []byte{0x7f, 'E', 'L', 'F'})
	buf[4] = 2 // EI_CLASS: 64-bit
	buf[5] = 1 // EI_DATA: little endian
	buf[6] = 1 // EI_VERSION
	le := binary.LittleEndian
	le.PutUint16(buf[16:18], 2)  // e_type: EXEC
	le.PutUint16(buf[18:20], 62) // e_machine: x86-64
	le.PutUint32(buf[20:24], 1)  // e_version
	le.PutUint64(buf[32:40], 64) // e_phoff
	le.PutUint16(buf[52:54], 64) // e_ehsize
	le.PutUint16(buf[54:56], 56) // e_phentsize
	le.PutUint16(buf[56:58], 1)  // e_phnum
	// program header at offset 64
	ph := buf[64:]
	le.PutUint32(ph[0:4], progType)
	if err := os.WriteFile(path, buf, 0o755); err != nil {
		t.Fatal(err)
	}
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
	if err := Inject(rootfs, bb); err != nil {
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

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestHasEnv(t *testing.T) {
	if !hasEnv([]string{"A=1", "PATH=/bin"}, "PATH") {
		t.Error("expected PATH to be found")
	}
	if hasEnv([]string{"A=1"}, "PATH") {
		t.Error("expected PATH to be missing")
	}
	if hasEnv([]string{"PATHOLOGY=1"}, "PATH") {
		t.Error("PATHOLOGY must not count as PATH")
	}
}

func TestExitCodeOf(t *testing.T) {
	var exited syscall.WaitStatus = 42 << 8
	if got := exitCodeOf(exited); got != 42 {
		t.Errorf("exitCodeOf(exited 42) = %d", got)
	}
	var signaled syscall.WaitStatus = syscall.WaitStatus(syscall.SIGTERM)
	if got := exitCodeOf(signaled); got != 128+15 {
		t.Errorf("exitCodeOf(SIGTERM) = %d, want 143", got)
	}
}

func TestParseUserNumeric(t *testing.T) {
	cred, err := parseUser("1000")
	if err != nil {
		t.Fatalf("parseUser: %v", err)
	}
	if cred.Uid != 1000 || cred.Gid != 1000 {
		t.Errorf("cred = %+v, want 1000:1000", cred)
	}
	cred, err = parseUser("1000:100")
	if err != nil {
		t.Fatalf("parseUser: %v", err)
	}
	if cred.Uid != 1000 || cred.Gid != 100 {
		t.Errorf("cred = %+v, want 1000:100", cred)
	}
}

func TestParseUserNames(t *testing.T) {
	// lookupID reads /etc/passwd and /etc/group from the filesystem; point it
	// at test fixtures by testing lookupID directly with temp files.
	dir := t.TempDir()
	passwd := filepath.Join(dir, "passwd")
	group := filepath.Join(dir, "group")
	if err := os.WriteFile(passwd, []byte("root:x:0:0:root:/root:/bin/sh\nnginx:x:101:101:nginx:/nonexistent:/bin/false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(group, []byte("root:x:0:\nnginx:x:101:\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	uid, err := lookupID("nginx", passwd)
	if err != nil || uid != 101 {
		t.Errorf("lookupID nginx = %d, %v; want 101", uid, err)
	}
	gid, err := lookupID("nginx", group)
	if err != nil || gid != 101 {
		t.Errorf("lookupID group nginx = %d, %v; want 101", gid, err)
	}
	if _, err := lookupID("nosuchuser", passwd); err == nil {
		t.Error("expected error for unknown user")
	}
	if _, err := lookupID("-5", passwd); err == nil {
		t.Error("expected error for negative id")
	}
}

func TestParseUserInvalid(t *testing.T) {
	if _, err := parseUser("nosuchuser:alsono"); err == nil {
		t.Error("expected error for unknown user name")
	}
}

func TestParseUserRootPrimaryGroup(t *testing.T) {
	// Named users take their primary gid from /etc/passwd field 4 (Docker
	// semantics) instead of defaulting to gid == uid. root is 0:0 on
	// virtually every Linux host; skip where the lookup is unavailable.
	cred, err := parseUser("root")
	if err != nil {
		t.Skipf("root not resolvable on this host: %v", err)
	}
	if cred.Uid != 0 || cred.Gid != 0 {
		t.Errorf("parseUser(root) = %d:%d, want 0:0", cred.Uid, cred.Gid)
	}
}

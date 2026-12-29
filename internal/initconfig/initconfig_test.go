package initconfig

import (
	"os"
	"path/filepath"
	"testing"
)

func TestArgv(t *testing.T) {
	cfg := Config{Entrypoint: []string{"/entry.sh"}, Cmd: []string{"nginx", "-g", "daemon off;"}}
	argv := cfg.Argv()
	want := []string{"/entry.sh", "nginx", "-g", "daemon off;"}
	if len(argv) != len(want) {
		t.Fatalf("Argv = %v, want %v", argv, want)
	}
	for i := range want {
		if argv[i] != want[i] {
			t.Errorf("Argv[%d] = %q, want %q", i, argv[i], want[i])
		}
	}

	only := Config{Cmd: []string{"/bin/sh"}}
	if got := only.Argv(); len(got) != 1 || got[0] != "/bin/sh" {
		t.Errorf("Argv with only cmd = %v", got)
	}
}

func TestValidate(t *testing.T) {
	if err := (Config{}).Validate(); err == nil {
		t.Error("expected error for empty config")
	}
	if err := (Config{Cmd: []string{"/bin/sh"}}).Validate(); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestWriteLoadRoundtrip(t *testing.T) {
	rootfs := t.TempDir()
	cfg := Config{
		Entrypoint: []string{"/docker-entrypoint.sh"},
		Cmd:        []string{"nginx", "-g", "daemon off;"},
		Env:        []string{"PATH=/usr/bin", "FOO=bar"},
		WorkingDir: "/app",
		User:       "nginx",
	}
	if err := Write(rootfs, cfg); err != nil {
		t.Fatalf("Write: %v", err)
	}
	path := filepath.Join(rootfs, "dockervm", "config.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("config not written at %s: %v", path, err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.WorkingDir != cfg.WorkingDir || got.User != cfg.User {
		t.Errorf("roundtrip mismatch: %+v", got)
	}
	if len(got.Env) != 2 || got.Env[1] != "FOO=bar" {
		t.Errorf("env roundtrip mismatch: %v", got.Env)
	}
	if len(got.Argv()) != 4 {
		t.Errorf("argv roundtrip mismatch: %v", got.Argv())
	}
}

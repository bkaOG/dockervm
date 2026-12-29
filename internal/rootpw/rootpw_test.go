package rootpw

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkaOG/dockervm/internal/runner"
)

func TestSet(t *testing.T) {
	rootfs := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootfs, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	const hash = "$6$rounds=5000$somesalt$thehash"
	fake := &runner.Fake{Outputs: map[string][]byte{
		HashCommand("openssl").String(): []byte(hash + "\n"),
	}}
	s := &Setter{R: fake, OpenSSLPath: "openssl"}
	if err := s.Set(context.Background(), rootfs, "secret"); err != nil {
		t.Fatalf("Set: %v", err)
	}

	// The password must be passed via stdin, never as an argument.
	for _, call := range fake.Calls {
		for _, a := range call.Args {
			if strings.Contains(a, "secret") {
				t.Errorf("plaintext password leaked into args: %v", call.Args)
			}
		}
	}
	if len(fake.Calls) != 1 || string(fake.Calls[0].Stdin) != "secret\n" {
		t.Errorf("expected password on stdin, calls = %+v", fake.Calls)
	}

	shadow, err := os.ReadFile(filepath.Join(rootfs, "etc/shadow"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(shadow), "root:"+hash+":") {
		t.Errorf("shadow = %q", shadow)
	}
	if strings.Contains(string(shadow), "secret") {
		t.Errorf("plaintext password written to shadow: %q", shadow)
	}
	passwd, err := os.ReadFile(filepath.Join(rootfs, "etc/passwd"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(passwd), "root:x:0:0:root:/root:/bin/sh") {
		t.Errorf("passwd = %q", passwd)
	}
}

func TestSetErrors(t *testing.T) {
	rootfs := t.TempDir()
	s := &Setter{R: &runner.Fake{}, OpenSSLPath: "openssl"}
	if err := s.Set(context.Background(), rootfs, ""); err == nil {
		t.Error("expected error for empty password")
	}

	fake := &runner.Fake{Outputs: map[string][]byte{
		HashCommand("openssl").String(): []byte("not-a-hash\n"),
	}}
	s = &Setter{R: fake, OpenSSLPath: "openssl"}
	if err := s.Set(context.Background(), rootfs, "secret"); err == nil {
		t.Error("expected error for unexpected openssl output")
	}
}

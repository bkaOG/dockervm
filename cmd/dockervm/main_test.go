package main

import (
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/bkaOG/dockervm/internal/manifest"
)

func TestParseInterspersed(t *testing.T) {
	newFS := func() *flag.FlagSet {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.String("image", "", "")
		fs.String("o", "", "")
		fs.Bool("kvm", false, "")
		fs.Int("vmid", 0, "")
		return fs
	}

	cases := []struct {
		name      string
		args      []string
		wantPos   []string
		wantImage string
		wantO     string
		wantKVM   bool
		wantVMID  int
	}{
		{
			name:    "flags after positional",
			args:    []string{"DIR", "--image", "nginx", "-o", "out"},
			wantPos: []string{"DIR"}, wantImage: "nginx", wantO: "out",
		},
		{
			name:    "flags before positional",
			args:    []string{"--image", "nginx", "DIR"},
			wantPos: []string{"DIR"}, wantImage: "nginx",
		},
		{
			name:    "inline equals value",
			args:    []string{"DIR", "--image=nginx:alpine"},
			wantPos: []string{"DIR"}, wantImage: "nginx:alpine",
		},
		{
			name:    "bool flag does not consume next arg",
			args:    []string{"DIR", "-kvm", "--image", "img"},
			wantPos: []string{"DIR"}, wantImage: "img", wantKVM: true,
		},
		{
			name:    "int flag with positional first",
			args:    []string{"DIR", "--vmid", "100"},
			wantPos: []string{"DIR"}, wantVMID: 100,
		},
		{
			name:    "double dash ends flags",
			args:    []string{"--image", "img", "--", "--not-a-flag"},
			wantPos: []string{"--not-a-flag"}, wantImage: "img",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := newFS()
			if err := parseInterspersed(fs, c.args); err != nil {
				t.Fatalf("parseInterspersed: %v", err)
			}
			if got := fs.Args(); !reflect.DeepEqual(got, c.wantPos) {
				t.Errorf("positionals = %v, want %v", got, c.wantPos)
			}
			if got := fs.Lookup("image").Value.String(); got != c.wantImage {
				t.Errorf("image = %q, want %q", got, c.wantImage)
			}
			if got := fs.Lookup("o").Value.String(); got != c.wantO {
				t.Errorf("o = %q, want %q", got, c.wantO)
			}
			if got := fs.Lookup("kvm").Value.String(); got != boolStr(c.wantKVM) {
				t.Errorf("kvm = %q, want %v", got, c.wantKVM)
			}
			if got := fs.Lookup("vmid").Value.String(); got != intStr(c.wantVMID) {
				t.Errorf("vmid = %q, want %d", got, c.wantVMID)
			}
		})
	}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func intStr(i int) string {
	return strconv.Itoa(i)
}

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{
		"nginx:alpine":                    "nginx-alpine",
		"docker.io/library/nginx":         "nginx",
		"registry.example.com/ns/img:1.2": "registry-example-com-ns-img-1-2",
		"my/image@sha256:abc":             "my-image-sha256-abc",
	}
	for in, want := range cases {
		if got := sanitizeName(in); got != want {
			t.Errorf("sanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDiskSpec(t *testing.T) {
	dir := t.TempDir()
	m := &manifest.Manifest{Files: map[string]string{"raw": "disk.img", "qcow2": "disk.qcow2"}}

	// Nothing on disk yet.
	if _, _, err := diskSpec(m, dir, "raw"); err == nil {
		t.Error("expected error when no image files exist")
	}

	writeTestFile(t, dir+"/disk.qcow2")
	// Prefer qcow2 when asked, fall back otherwise.
	p, f, err := diskSpec(m, dir, "qcow2")
	if err != nil || f != "qcow2" || p != dir+"/disk.qcow2" {
		t.Errorf("diskSpec qcow2 = %q, %q, %v", p, f, err)
	}
	p, f, err = diskSpec(m, dir, "raw")
	if err != nil || f != "qcow2" {
		t.Errorf("diskSpec raw fallback = %q, %q, %v; want qcow2 fallback", p, f, err)
	}

	writeTestFile(t, dir+"/disk.img")
	p, f, err = diskSpec(m, dir, "raw")
	if err != nil || f != "raw" || p != dir+"/disk.img" {
		t.Errorf("diskSpec raw = %q, %q, %v", p, f, err)
	}
}

func writeTestFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStringListFlag(t *testing.T) {
	var f stringListFlag
	if err := f.Set("a"); err != nil {
		t.Fatal(err)
	}
	if err := f.Set("b"); err != nil {
		t.Fatal(err)
	}
	if len(f) != 2 || f[0] != "a" || f[1] != "b" {
		t.Errorf("flag = %v", f)
	}
	if f.String() != "a,b" {
		t.Errorf("String() = %q", f.String())
	}
}

func TestResolveKeys(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "keys.txt")
	if err := os.WriteFile(keyFile, []byte("ssh-ed25519 AAAA key1\n\n  \nssh-rsa BBBB key2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	keys, err := resolveKeys([]string{"ssh-ed25519 CCCC inline", "@" + keyFile, "  "})
	if err != nil {
		t.Fatalf("resolveKeys: %v", err)
	}
	want := []string{"ssh-ed25519 CCCC inline", "ssh-ed25519 AAAA key1", "ssh-rsa BBBB key2"}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("keys = %v, want %v", keys, want)
	}

	if _, err := resolveKeys([]string{"@" + filepath.Join(dir, "missing")}); err == nil {
		t.Error("expected error for missing key file")
	}

	keys, err = resolveKeys(nil)
	if err != nil || len(keys) != 0 {
		t.Errorf("empty input = %v, %v", keys, err)
	}
}

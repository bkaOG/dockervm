package main

import (
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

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
	if _, _, err := diskSpec(m, dir, "raw", false); err == nil {
		t.Error("expected error when no image files exist")
	}

	writeTestFile(t, dir+"/disk.qcow2")
	// Prefer qcow2 when asked, fall back otherwise.
	p, f, err := diskSpec(m, dir, "qcow2", false)
	if err != nil || f != "qcow2" || p != dir+"/disk.qcow2" {
		t.Errorf("diskSpec qcow2 = %q, %q, %v", p, f, err)
	}
	p, f, err = diskSpec(m, dir, "raw", false)
	if err != nil || f != "qcow2" {
		t.Errorf("diskSpec raw fallback = %q, %q, %v; want qcow2 fallback", p, f, err)
	}

	writeTestFile(t, dir+"/disk.img")
	p, f, err = diskSpec(m, dir, "raw", false)
	if err != nil || f != "raw" || p != dir+"/disk.img" {
		t.Errorf("diskSpec raw = %q, %q, %v", p, f, err)
	}
}

func TestDiskSpecStrict(t *testing.T) {
	dir := t.TempDir()
	m := &manifest.Manifest{Files: map[string]string{"raw": "disk.img", "qcow2": "disk.qcow2"}}
	writeTestFile(t, dir+"/disk.img") // only raw exists

	// Strict mode: requesting qcow2 must fail instead of silently falling
	// back to raw (nomad artifact URL and drive path must agree).
	if _, _, err := diskSpec(m, dir, "qcow2", true); err == nil {
		t.Error("strict mode: expected error when requested format is missing")
	} else if !strings.Contains(err.Error(), "qcow2") {
		t.Errorf("strict error should name the format: %v", err)
	}

	// Strict mode with a format absent from the manifest entirely.
	mNoQCOW2 := &manifest.Manifest{Files: map[string]string{"raw": "disk.img"}}
	if _, _, err := diskSpec(mNoQCOW2, dir, "qcow2", true); err == nil ||
		!strings.Contains(err.Error(), "manifest lists no qcow2") {
		t.Errorf("expected clear manifest-missing error, got %v", err)
	}

	// Strict mode succeeds when the requested format exists.
	writeTestFile(t, dir+"/disk.qcow2")
	p, f, err := diskSpec(m, dir, "qcow2", true)
	if err != nil || f != "qcow2" || p != dir+"/disk.qcow2" {
		t.Errorf("strict qcow2 = %q, %q, %v", p, f, err)
	}

	// Non-strict mode still falls back.
	p, f, err = diskSpec(m, dir, "qcow2", false)
	if err != nil || f != "qcow2" {
		t.Errorf("non-strict = %q, %q, %v", p, f, err)
	}
	os.Remove(dir + "/disk.qcow2")
	p, f, err = diskSpec(m, dir, "qcow2", false)
	if err != nil || f != "raw" || p != dir+"/disk.img" {
		t.Errorf("non-strict fallback = %q, %q, %v", p, f, err)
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

func TestLoadConfigFor(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "custom.yaml")
	if err := os.WriteFile(cfgPath, []byte("build:\n  diskSize: 4G\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Explicit --config flag (both forms).
	for _, args := range [][]string{
		{"--config", cfgPath},
		{"--config=" + cfgPath},
		{"-config", cfgPath},
	} {
		cfg, path, err := loadConfigFor(args)
		if err != nil {
			t.Fatalf("loadConfigFor(%v): %v", args, err)
		}
		if path != cfgPath || cfg.Build.DiskSize != "4G" {
			t.Errorf("loadConfigFor(%v) = %q, %+v", args, path, cfg.Build)
		}
	}

	// Missing explicit file is an error.
	if _, _, err := loadConfigFor([]string{"--config", filepath.Join(dir, "nope")}); err == nil {
		t.Error("expected error for missing explicit config")
	}

	// Discovery: dockervm.yaml in the current directory.
	old, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	if err := os.WriteFile(filepath.Join(dir, "dockervm.yaml"), []byte("run:\n  memory: 2048\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, path, err := loadConfigFor(nil)
	if err != nil {
		t.Fatalf("discovery: %v", err)
	}
	if path != "dockervm.yaml" || cfg.Run.Memory == nil || *cfg.Run.Memory != 2048 {
		t.Errorf("discovery = %q, %+v", path, cfg.Run)
	}
}

func TestDefaultHelpers(t *testing.T) {
	if strDefault("", "x") != "x" || strDefault("y", "x") != "y" {
		t.Error("strDefault broken")
	}
	five := 5
	if intDefault(nil, 3) != 3 || intDefault(&five, 3) != 5 {
		t.Error("intDefault broken")
	}
	zero := 0
	if intDefault(&zero, 3) != 0 {
		t.Error("intDefault must respect explicit zero")
	}
	falseValue := false
	if boolDefault(nil, true) != true || boolDefault(&falseValue, true) != false {
		t.Error("boolDefault must respect explicit false")
	}
	if d, err := durationDefault("", time.Second); err != nil || d != time.Second {
		t.Errorf("durationDefault empty = %v, %v", d, err)
	}
	if d, err := durationDefault("2s", time.Second); err != nil || d != 2*time.Second {
		t.Errorf("durationDefault 2s = %v, %v", d, err)
	}
	if _, err := durationDefault("bogus", time.Second); err == nil {
		t.Error("expected error for invalid duration")
	}
}

// TestFlagPrecedenceMechanism verifies the precedence design: config values
// become flag defaults, and explicitly passed flags override them.
func TestFlagPrecedenceMechanism(t *testing.T) {
	cfgDiskSize := "4G" // from YAML
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	diskSize := fs.String("disk-size", strDefault(cfgDiskSize, "2G"), "")
	memory := fs.Int("memory", intDefault(nil, 512), "")

	// No explicit flags: config/default values apply.
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	if *diskSize != "4G" || *memory != 512 {
		t.Errorf("defaults = %q, %d; want 4G, 512", *diskSize, *memory)
	}

	// Explicit flags override config values.
	fs2 := flag.NewFlagSet("test2", flag.ContinueOnError)
	diskSize2 := fs2.String("disk-size", strDefault(cfgDiskSize, "2G"), "")
	if err := fs2.Parse([]string{"--disk-size", "8G"}); err != nil {
		t.Fatal(err)
	}
	if *diskSize2 != "8G" {
		t.Errorf("override = %q, want 8G", *diskSize2)
	}
}

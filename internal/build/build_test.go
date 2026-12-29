package build

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkaOG/dockervm/internal/initconfig"
	"github.com/bkaOG/dockervm/internal/manifest"
	"github.com/bkaOG/dockervm/internal/runner"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func cmdKey(name string, args ...string) string {
	return runner.Command{Name: name, Args: args}.String()
}

// TestPipeline runs the whole build orchestration against a recording fake
// runner, with real filesystem side effects (temp dirs, sparse image file,
// injected config) and explicit paths for every autodetected ingredient.
func TestPipeline(t *testing.T) {
	tmp := t.TempDir()
	kernel := filepath.Join(tmp, "vmlinuz-host")
	systemdBoot := filepath.Join(tmp, "systemd-bootx64.efi")
	initBin := filepath.Join(tmp, "dockervm-init")
	writeFile(t, kernel, "fake-kernel")
	writeFile(t, systemdBoot, "fake-boot")
	writeFile(t, initBin, "fake-init")

	outDir := filepath.Join(tmp, "out")

	inspectCfgKey := cmdKey("docker", "image", "inspect", "nginx:alpine", "--format", "{{json .Config}}")
	// The build's temp directory is removed when Run returns, so inspect the
	// injected rootfs from inside the hook while mkfs.ext4 runs.
	var injectedCfg initconfig.Config
	var injectedCfgErr error
	var initMode os.FileMode
	var initStatErr error
	fake := &runner.Fake{
		Outputs: map[string][]byte{
			cmdKey("docker", "image", "inspect", "nginx:alpine"): []byte(`[{}]`),
			inspectCfgKey: []byte(`{"Entrypoint":["/docker-entrypoint.sh"],"Cmd":["nginx","-g","daemon off;"],"Env":["PATH=/usr/bin"],"WorkingDir":""}`),
		},
		Hook: func(cmd runner.Command, stdout io.Writer) error {
			if cmd.Name != "mkfs.ext4" {
				return nil
			}
			rootfsDir := cmd.Args[indexOfArg(cmd.Args, "-d")+1]
			injectedCfg, injectedCfgErr = initconfig.Load(filepath.Join(rootfsDir, "dockervm", "config.json"))
			var st os.FileInfo
			st, initStatErr = os.Stat(filepath.Join(rootfsDir, "dockervm-init"))
			if initStatErr == nil {
				initMode = st.Mode().Perm()
			}
			return nil
		},
	}

	res, err := Run(context.Background(), Options{
		Image:           "nginx:alpine",
		OutputDir:       outDir,
		DiskSize:        256 << 20,
		ESPSize:         32 << 20,
		Formats:         []string{"raw", "qcow2"},
		KernelPath:      kernel,
		SystemdBootPath: systemdBoot,
		InitBinaryPath:  initBin,
		Extraction:      ExtractionPlain,
		R:               fake,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	// --- Manifest ---
	m, err := manifest.Load(outDir)
	if err != nil {
		t.Fatalf("manifest not written: %v", err)
	}
	if m.SourceImage != "nginx:alpine" {
		t.Errorf("SourceImage = %q", m.SourceImage)
	}
	if m.DiskSizeBytes != 256<<20 {
		t.Errorf("DiskSizeBytes = %d", m.DiskSizeBytes)
	}
	if m.RootPARTUUID == "" || !strings.Contains(m.KernelCmdline, "root=PARTUUID="+m.RootPARTUUID) {
		t.Errorf("cmdline %q does not reference RootPARTUUID %q", m.KernelCmdline, m.RootPARTUUID)
	}
	if !strings.Contains(m.KernelCmdline, "init=/dockervm-init") {
		t.Errorf("cmdline missing init: %q", m.KernelCmdline)
	}
	if m.OwnershipPreserved {
		t.Errorf("plain extraction must report OwnershipPreserved=false")
	}
	if len(m.Warnings) == 0 {
		t.Errorf("plain extraction must produce a warning")
	}
	if m.Files["raw"] != "disk.img" || m.Files["qcow2"] != "disk.qcow2" || m.Files["kernel"] != "vmlinuz" {
		t.Errorf("Files = %v", m.Files)
	}

	// --- Output files ---
	for _, f := range []string{"disk.img", "vmlinuz", manifest.FileName} {
		if _, err := os.Stat(filepath.Join(outDir, f)); err != nil {
			t.Errorf("expected output file %s: %v", f, err)
		}
	}
	st, err := os.Stat(filepath.Join(outDir, "disk.img"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != 256<<20 {
		t.Errorf("disk.img size = %d, want %d", st.Size(), 256<<20)
	}

	// --- Injected rootfs content (captured by the hook during mkfs.ext4) ---
	if injectedCfgErr != nil {
		t.Fatalf("injected config missing: %v", injectedCfgErr)
	}
	if got := injectedCfg.Argv(); len(got) != 4 || got[0] != "/docker-entrypoint.sh" || got[1] != "nginx" {
		t.Errorf("injected argv = %v", got)
	}
	if initStatErr != nil {
		t.Errorf("init binary not injected: %v", initStatErr)
	} else if initMode != 0o755 {
		t.Errorf("init binary mode = %o, want 755", initMode)
	}

	// --- Command sequence ---
	cmds := fake.Commands()
	joined := strings.Join(cmds, "\n")
	for _, want := range []string{
		"docker image inspect nginx:alpine",
		"sfdisk " + filepath.Join(outDir, "disk.img"),
		"mkfs.ext4",
		"mkfs.vfat",
		"mmd",
		"mcopy",
		"qemu-img convert -f raw -O qcow2",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing command containing %q in:\n%s", want, joined)
		}
	}
	// No pull expected: the image exists locally.
	if strings.Contains(joined, "docker pull") {
		t.Errorf("unexpected docker pull:\n%s", joined)
	}
	// Temporary export container must be removed (deferred cleanup).
	rmSeen := false
	for _, c := range cmds {
		if strings.HasPrefix(c, "docker rm -f dockervm-export-") {
			rmSeen = true
		}
	}
	if !rmSeen {
		t.Errorf("export container cleanup missing:\n%s", joined)
	}
	// ESP must receive the bootloader at the UEFI fallback path.
	fallbackSeen := false
	for _, c := range fake.Calls {
		if c.Name == "mcopy" && c.Args[len(c.Args)-1] == "::/EFI/BOOT/BOOTX64.EFI" {
			fallbackSeen = true
		}
	}
	if !fallbackSeen {
		t.Errorf("systemd-boot not copied to EFI/BOOT/BOOTX64.EFI:\n%s", joined)
	}

	if res.ImageRef != "nginx:alpine" {
		t.Errorf("ImageRef = %q", res.ImageRef)
	}
	summary := res.Summarize()
	if !strings.Contains(summary, "256M") || !strings.Contains(summary, "WARNING") {
		t.Errorf("unexpected summary:\n%s", summary)
	}
}

func indexOfArg(args []string, want string) int {
	for i, a := range args {
		if a == want {
			return i
		}
	}
	return -1
}

func TestPipelineFromDockerfile(t *testing.T) {
	tmp := t.TempDir()
	kernel := filepath.Join(tmp, "vmlinuz")
	systemdBoot := filepath.Join(tmp, "boot.efi")
	initBin := filepath.Join(tmp, "dockervm-init")
	writeFile(t, kernel, "k")
	writeFile(t, systemdBoot, "b")
	writeFile(t, initBin, "i")
	dockerfile := filepath.Join(tmp, "Dockerfile")
	writeFile(t, dockerfile, "FROM scratch\n")

	fake := &runner.Fake{
		Outputs: map[string][]byte{
			cmdKey("docker", "image", "inspect", "mytag", "--format", "{{json .Config}}"): []byte(`{"Cmd":["/bin/app"]}`),
		},
	}
	_, err := Run(context.Background(), Options{
		Dockerfile:      dockerfile,
		Tag:             "mytag",
		OutputDir:       filepath.Join(tmp, "out"),
		DiskSize:        128 << 20,
		ESPSize:         32 << 20,
		Formats:         []string{"raw"},
		KernelPath:      kernel,
		SystemdBootPath: systemdBoot,
		InitBinaryPath:  initBin,
		Extraction:      ExtractionPlain,
		R:               fake,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	cmds := fake.Commands()
	if cmds[0] != "docker build -t mytag -f "+dockerfile+" "+tmp {
		t.Errorf("first command = %q, want docker build", cmds[0])
	}
}

func TestPipelineValidatesInput(t *testing.T) {
	base := Options{
		OutputDir: t.TempDir(),
		DiskSize:  1 << 30,
		ESPSize:   128 << 20,
		Formats:   []string{"raw"},
	}
	if _, err := Run(context.Background(), base); err == nil {
		t.Error("expected error when neither Dockerfile nor Image is set")
	}
	both := base
	both.Dockerfile = "Dockerfile"
	both.Image = "img"
	if _, err := Run(context.Background(), both); err == nil {
		t.Error("expected error when both Dockerfile and Image are set")
	}
	badFormat := base
	badFormat.Image = "img"
	badFormat.Formats = []string{"vmdk"}
	if _, err := Run(context.Background(), badFormat); err == nil {
		t.Error("expected error for unknown format")
	}
}

func TestPipelineNoCmdNoEntrypoint(t *testing.T) {
	tmp := t.TempDir()
	fake := &runner.Fake{
		Outputs: map[string][]byte{
			cmdKey("docker", "image", "inspect", "img"):                                 []byte(`[{}]`),
			cmdKey("docker", "image", "inspect", "img", "--format", "{{json .Config}}"): []byte(`{}`),
		},
	}
	_, err := Run(context.Background(), Options{
		Image:      "img",
		OutputDir:  filepath.Join(tmp, "out"),
		DiskSize:   128 << 20,
		ESPSize:    32 << 20,
		Formats:    []string{"raw"},
		Extraction: ExtractionPlain,
		R:          fake,
	})
	if err == nil || !strings.Contains(err.Error(), "entrypoint") {
		t.Errorf("expected entrypoint/cmd error, got %v", err)
	}
}

func TestExtractRootfsModes(t *testing.T) {
	tmp := t.TempDir()
	tarPath := filepath.Join(tmp, "rootfs.tar")
	writeFile(t, tarPath, "tar")

	// Plain mode: no ownership preservation, warning emitted.
	mode, state, warnings, err := extractRootfs(context.Background(), &runner.Fake{}, ExtractionPlain, tarPath, filepath.Join(tmp, "r1"), tmp)
	if err != nil {
		t.Fatalf("plain: %v", err)
	}
	if mode != ExtractionPlain || state != "" || len(warnings) == 0 {
		t.Errorf("plain mode = %q state=%q warnings=%v", mode, state, warnings)
	}

	// Fakeroot mode: state file path returned for mkfs replay.
	fake := &runner.Fake{}
	mode, state, warnings, err = extractRootfs(context.Background(), fake, ExtractionFakeroot, tarPath, filepath.Join(tmp, "r2"), tmp)
	if err != nil {
		t.Fatalf("fakeroot: %v", err)
	}
	if mode != ExtractionFakeroot || state == "" || len(warnings) != 0 {
		t.Errorf("fakeroot mode = %q state=%q warnings=%v", mode, state, warnings)
	}
	if len(fake.Calls) != 1 || fake.Calls[0].Name != "fakeroot" {
		t.Errorf("fakeroot calls = %v", fake.Commands())
	} else {
		args := fake.Calls[0].Args
		if args[0] != "-s" || args[1] != state || args[2] != "tar" {
			t.Errorf("fakeroot args = %v", args)
		}
	}

	// Root mode: tar with --same-owner.
	fake = &runner.Fake{}
	mode, _, _, err = extractRootfs(context.Background(), fake, ExtractionRoot, tarPath, filepath.Join(tmp, "r3"), tmp)
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	if mode != ExtractionRoot {
		t.Errorf("mode = %q", mode)
	}
	joined := strings.Join(fake.Calls[0].Args, " ")
	if !strings.Contains(joined, "--same-owner") || !strings.Contains(joined, "--numeric-owner") {
		t.Errorf("root tar args = %v", fake.Calls[0].Args)
	}

	// Unknown mode errors.
	if _, _, _, err := extractRootfs(context.Background(), &runner.Fake{}, "bogus", tarPath, filepath.Join(tmp, "r4"), tmp); err == nil {
		t.Error("expected error for unknown extraction mode")
	}
}

func TestFindInitBinaryExplicit(t *testing.T) {
	tmp := t.TempDir()
	p := filepath.Join(tmp, "dockervm-init")
	writeFile(t, p, "init")
	got, err := findInitBinary(p)
	if err != nil {
		t.Fatalf("findInitBinary: %v", err)
	}
	if got != p {
		t.Errorf("findInitBinary = %q, want %q", got, p)
	}
	if _, err := findInitBinary(filepath.Join(tmp, "missing")); err == nil {
		t.Error("expected error for missing explicit init binary")
	}
}

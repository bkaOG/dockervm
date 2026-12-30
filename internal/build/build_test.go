package build

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkaOG/dockervm/internal/initconfig"
	"github.com/bkaOG/dockervm/internal/manifest"
	"github.com/bkaOG/dockervm/internal/rootpw"
	"github.com/bkaOG/dockervm/internal/runner"
	"github.com/bkaOG/dockervm/internal/ssh"
	"github.com/bkaOG/dockervm/internal/testutil"
)

// TestMain silences slog output during tests (the pipeline logs phases via
// slog; tests assert behavior, not log lines).
func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeGuestELF writes a minimal static x86-64 ELF so the pipeline's
// architecture validation accepts the fake guest binary (init, busybox,
// sshd must be real ELF files of the target arch).
func writeGuestELF(t *testing.T, path string) {
	t.Helper()
	testutil.WriteTestELF(t, path, 1) // PT_LOAD: static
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
	busyboxBin := filepath.Join(tmp, "busybox")
	writeFile(t, kernel, "fake-kernel")
	writeFile(t, systemdBoot, "fake-boot")
	writeGuestELF(t, initBin)
	// Dynamic ELF (PT_INTERP): exercises the not-static busybox warning path.
	testutil.WriteTestELF(t, busyboxBin, 3)

	outDir := filepath.Join(tmp, "out")

	inspectCfgKey := cmdKey("docker", "image", "inspect", "nginx:alpine", "--format", "{{json .Config}}")
	// The build's temp directory is removed when Run returns, so inspect the
	// injected rootfs from inside the hook while mkfs.ext4 runs.
	var injectedCfg initconfig.Config
	var injectedCfgErr error
	var initMode os.FileMode
	var initStatErr error
	var busyboxInjected, shellLink, udhcpcScript bool
	fake := &runner.Fake{
		Outputs: map[string][]byte{
			cmdKey("docker", "image", "inspect", "nginx:alpine"): []byte(`[{}]`),
			inspectCfgKey: []byte(`{"Entrypoint":["/docker-entrypoint.sh"],"Cmd":["nginx","-g","daemon off;"],"Env":["PATH=/usr/bin"],"WorkingDir":"","ExposedPorts":{"80/tcp":{},"53/udp":{}}}`),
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
			_, busyboxErr := os.Stat(filepath.Join(rootfsDir, "bin", "busybox"))
			busyboxInjected = busyboxErr == nil
			_, shellErr := os.Lstat(filepath.Join(rootfsDir, "bin", "sh"))
			shellLink = shellErr == nil
			_, scriptErr := os.Stat(filepath.Join(rootfsDir, "etc", "udhcpc", "dockervm.script"))
			udhcpcScript = scriptErr == nil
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
		BusyboxPath:     busyboxBin,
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

	// --- New runtime behavior fields ---
	if m.NetworkMode != "dhcp" {
		t.Errorf("NetworkMode = %q, want dhcp default", m.NetworkMode)
	}
	if m.RestartPolicy != "on-failure" {
		t.Errorf("RestartPolicy = %q, want on-failure default", m.RestartPolicy)
	}
	if m.Hostname != "dockervm" {
		t.Errorf("Hostname = %q, want dockervm default", m.Hostname)
	}
	if !m.BusyboxIncluded {
		t.Errorf("BusyboxIncluded = false, want true")
	}
	if len(m.Ports) != 2 || m.Ports[0].Number != 53 || m.Ports[0].Proto != "udp" ||
		m.Ports[1].Number != 80 || m.Ports[1].Proto != "tcp" {
		t.Errorf("Ports = %+v, want sorted [53/udp 80/tcp]", m.Ports)
	}
	// The fake busybox is not an ELF, so a warning must be recorded.
	foundBBWarning := false
	for _, w := range m.Warnings {
		if strings.Contains(w, "busybox") {
			foundBBWarning = true
		}
	}
	if !foundBBWarning {
		t.Errorf("expected a busybox warning in %v", m.Warnings)
	}

	// --- Injected guest tooling (captured by the hook during mkfs.ext4) ---
	if !busyboxInjected {
		t.Errorf("busybox not injected into rootfs")
	}
	if !shellLink {
		t.Errorf("/bin/sh symlink not created")
	}
	if !udhcpcScript {
		t.Errorf("udhcpc script not installed")
	}
	if injectedCfg.Network.Mode != "dhcp" || injectedCfg.Restart.Policy != "on-failure" {
		t.Errorf("injected config network/restart = %+v / %+v", injectedCfg.Network, injectedCfg.Restart)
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
	busyboxBin := filepath.Join(tmp, "busybox")
	writeFile(t, kernel, "k")
	writeFile(t, systemdBoot, "b")
	writeGuestELF(t, initBin)
	writeGuestELF(t, busyboxBin)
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
		BusyboxPath:     busyboxBin,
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

func TestValidateRuntimeOpts(t *testing.T) {
	valid := Options{NetworkMode: "dhcp", Restart: "on-failure"}
	if err := validateRuntimeOpts(valid); err != nil {
		t.Errorf("valid opts rejected: %v", err)
	}
	cases := []Options{
		{NetworkMode: "bogus", Restart: "no"},
		{NetworkMode: "static", Restart: "no"}, // missing IP
		{NetworkMode: "static", StaticIP: "not-an-ip", Restart: "no"},
		{NetworkMode: "static", StaticIP: "10.0.0.5/24", Gateway: "bad", Restart: "no"},
		{NetworkMode: "static", StaticIP: "10.0.0.5/24", DNS: []string{"bad"}, Restart: "no"},
		{NetworkMode: "none", Restart: "bogus"},
		{NetworkMode: "none", Restart: "no", MaxRetries: -1},
	}
	for i, o := range cases {
		if err := validateRuntimeOpts(o); err == nil {
			t.Errorf("case %d: expected error for %+v", i, o)
		}
	}
	static := Options{NetworkMode: "static", StaticIP: "10.0.0.5/24", Gateway: "10.0.0.1", DNS: []string{"1.1.1.1"}, Restart: "always", MaxRetries: 3}
	if err := validateRuntimeOpts(static); err != nil {
		t.Errorf("valid static opts rejected: %v", err)
	}
}

func TestSetDefaults(t *testing.T) {
	o := Options{}
	o.setDefaults()
	if o.NetworkMode != "dhcp" || o.Restart != "on-failure" || o.Hostname != "dockervm" || o.BackoffMs != 1000 {
		t.Errorf("defaults = %+v", o)
	}
	if o.SSHPort != 22 {
		t.Errorf("SSHPort = %d, want 22", o.SSHPort)
	}
}

// TestPipelineSSH runs the full pipeline with SSH (OpenSSH + PQ KEX) and a
// root password enabled, verifying injection via the mkfs.ext4 hook.
func TestPipelineSSH(t *testing.T) {
	tmp := t.TempDir()
	kernel := filepath.Join(tmp, "vmlinuz")
	systemdBoot := filepath.Join(tmp, "boot.efi")
	initBin := filepath.Join(tmp, "dockervm-init")
	busyboxBin := filepath.Join(tmp, "busybox")
	sshd := filepath.Join(tmp, "sshd")
	sshdSession := filepath.Join(tmp, "sshd-session")
	sshKeygen := filepath.Join(tmp, "ssh-keygen")
	libcrypto := filepath.Join(tmp, "libcrypto.so.3")
	for _, p := range []string{kernel, systemdBoot, sshdSession, sshKeygen, libcrypto} {
		writeFile(t, p, "fake-"+filepath.Base(p))
	}
	for _, p := range []string{initBin, busyboxBin, sshd} {
		writeGuestELF(t, p)
	}

	lddOut := "linux-vdso.so.1 (0x00007ffd)\n\tlibcrypto.so.3 => " + libcrypto + " (0x00007f)\n"
	const sshPubKey = "ssh-ed25519 AAAATEST user@host"
	const pwHash = "$6$rounds=5000$salt$Xh37pQ9mZr"

	var cfgContent, shadowContent, passwdContent, authorizedKeys string
	var sshdInjected, libInjected, sessionInjected bool
	fake := &runner.Fake{
		Outputs: map[string][]byte{
			cmdKey("docker", "image", "inspect", "img"):                                 []byte(`[{}]`),
			cmdKey("docker", "image", "inspect", "img", "--format", "{{json .Config}}"): []byte(`{"Cmd":["/bin/app"]}`),
			ssh.VersionCommand(sshd).String():                                           []byte("OpenSSH_10.0p2 Debian-1\n"),
			ssh.LDDCommand(sshd).String():                                               []byte(lddOut),
			ssh.LDDCommand(sshdSession).String():                                        []byte("not a dynamic executable\n"),
			rootpw.HashCommand("openssl").String():                                      []byte(pwHash + "\n"),
		},
		Hook: func(cmd runner.Command, stdout io.Writer) error {
			switch cmd.Name {
			case sshKeygen:
				for i, a := range cmd.Args {
					if a == "-f" && i+1 < len(cmd.Args) {
						if err := os.MkdirAll(filepath.Dir(cmd.Args[i+1]), 0o755); err != nil {
							return err
						}
						return os.WriteFile(cmd.Args[i+1], []byte("KEY"), 0o600)
					}
				}
			case "mkfs.ext4":
				rootfsDir := cmd.Args[indexOfArg(cmd.Args, "-d")+1]
				read := func(p string) string {
					data, _ := os.ReadFile(filepath.Join(rootfsDir, p))
					return string(data)
				}
				cfgContent = read("etc/ssh/sshd_config")
				shadowContent = read("etc/shadow")
				passwdContent = read("etc/passwd")
				authorizedKeys = read("root/.ssh/authorized_keys")
				_, err1 := os.Stat(filepath.Join(rootfsDir, "usr/sbin/sshd"))
				sshdInjected = err1 == nil
				_, err2 := os.Stat(filepath.Join(rootfsDir, strings.TrimPrefix(libcrypto, "/")))
				libInjected = err2 == nil
				_, err3 := os.Stat(filepath.Join(rootfsDir, strings.TrimPrefix(sshdSession, "/")))
				sessionInjected = err3 == nil
			}
			return nil
		},
	}

	res, err := Run(context.Background(), Options{
		Image:             "img",
		OutputDir:         filepath.Join(tmp, "out"),
		DiskSize:          128 << 20,
		ESPSize:           32 << 20,
		Formats:           []string{"raw"},
		KernelPath:        kernel,
		SystemdBootPath:   systemdBoot,
		InitBinaryPath:    initBin,
		BusyboxPath:       busyboxBin,
		SSH:               true,
		SSHPasswordAuth:   true,
		SSHAuthorizedKeys: []string{sshPubKey},
		SSHDPath:          sshd,
		SSHDSessionPath:   sshdSession,
		SSHKeygenPath:     sshKeygen,
		RootPassword:      "secret",
		OpenSSLPath:       "openssl",
		Extraction:        ExtractionPlain,
		R:                 fake,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	m := res.Manifest
	if !m.SSHEnabled || m.SSHServerVersion != "10.0" || !m.SSHPasswordAuth || !m.RootPasswordSet || m.SSHPort != 22 {
		t.Errorf("manifest SSH fields = enabled:%v version:%q pwAuth:%v pwSet:%v port:%d",
			m.SSHEnabled, m.SSHServerVersion, m.SSHPasswordAuth, m.RootPasswordSet, m.SSHPort)
	}
	if !sshdInjected || !libInjected || !sessionInjected {
		t.Errorf("injection: sshd=%v lib=%v session=%v", sshdInjected, libInjected, sessionInjected)
	}
	if !strings.Contains(cfgContent, "mlkem768x25519-sha256") {
		t.Errorf("sshd_config missing PQ KEX:\n%s", cfgContent)
	}
	if !strings.Contains(cfgContent, "PermitRootLogin yes") || !strings.Contains(cfgContent, "PasswordAuthentication yes") {
		t.Errorf("sshd_config missing password-auth settings:\n%s", cfgContent)
	}
	if !strings.Contains(shadowContent, "root:"+pwHash+":") {
		t.Errorf("shadow missing root hash:\n%s", shadowContent)
	}
	if strings.Contains(shadowContent, "secret") {
		t.Errorf("plaintext password leaked into shadow")
	}
	if !strings.Contains(passwdContent, "sshd:x:110:65534") {
		t.Errorf("passwd missing sshd user:\n%s", passwdContent)
	}
	if authorizedKeys != sshPubKey+"\n" {
		t.Errorf("authorized_keys = %q", authorizedKeys)
	}
}

// TestPipelineSSHLegacyVersion verifies OpenSSH 9.6 installs: accepted (PQ
// via sntrup761), no sshd-session required, and the generated config omits
// mlkem768 (which that sshd would reject).
func TestPipelineSSHLegacyVersion(t *testing.T) {
	tmp := t.TempDir()
	kernel := filepath.Join(tmp, "vmlinuz")
	systemdBoot := filepath.Join(tmp, "boot.efi")
	initBin := filepath.Join(tmp, "dockervm-init")
	busyboxBin := filepath.Join(tmp, "busybox")
	sshd := filepath.Join(tmp, "sshd")
	sshKeygen := filepath.Join(tmp, "ssh-keygen")
	for _, p := range []string{kernel, systemdBoot, sshKeygen} {
		writeFile(t, p, "fake-"+filepath.Base(p))
	}
	for _, p := range []string{initBin, busyboxBin, sshd} {
		writeGuestELF(t, p)
	}

	var cfgContent string
	fake := &runner.Fake{
		Outputs: map[string][]byte{
			cmdKey("docker", "image", "inspect", "img"):                                 []byte(`[{}]`),
			cmdKey("docker", "image", "inspect", "img", "--format", "{{json .Config}}"): []byte(`{"Cmd":["/bin/app"]}`),
			ssh.VersionCommand(sshd).String():                                           []byte("OpenSSH_9.6p1\n"),
			ssh.LDDCommand(sshd).String():                                               []byte("not a dynamic executable\n"),
		},
		Hook: func(cmd runner.Command, stdout io.Writer) error {
			switch cmd.Name {
			case sshKeygen:
				for i, a := range cmd.Args {
					if a == "-f" && i+1 < len(cmd.Args) {
						if err := os.MkdirAll(filepath.Dir(cmd.Args[i+1]), 0o755); err != nil {
							return err
						}
						return os.WriteFile(cmd.Args[i+1], []byte("KEY"), 0o600)
					}
				}
			case "mkfs.ext4":
				rootfsDir := cmd.Args[indexOfArg(cmd.Args, "-d")+1]
				data, _ := os.ReadFile(filepath.Join(rootfsDir, "etc/ssh/sshd_config"))
				cfgContent = string(data)
			}
			return nil
		},
	}

	res, err := Run(context.Background(), Options{
		Image:           "img",
		OutputDir:       filepath.Join(tmp, "out"),
		DiskSize:        128 << 20,
		ESPSize:         32 << 20,
		Formats:         []string{"raw"},
		KernelPath:      kernel,
		SystemdBootPath: systemdBoot,
		InitBinaryPath:  initBin,
		BusyboxPath:     busyboxBin,
		SSH:             true,
		SSHDPath:        sshd,
		SSHKeygenPath:   sshKeygen,
		Extraction:      ExtractionPlain,
		R:               fake,
	})
	if err != nil {
		t.Fatalf("Run with OpenSSH 9.6: %v", err)
	}
	if res.Manifest.SSHServerVersion != "9.6" {
		t.Errorf("SSHServerVersion = %q, want 9.6", res.Manifest.SSHServerVersion)
	}
	if strings.Contains(cfgContent, "mlkem768") || !strings.Contains(cfgContent, "sntrup761x25519-sha512@openssh.com") {
		t.Errorf("9.6 config should be sntrup761-only:\n%s", cfgContent)
	}
	// No sshd-session lookup should have been attempted.
	for _, c := range fake.Commands() {
		if strings.Contains(c, "sshd-session") {
			t.Errorf("unexpected sshd-session command for 9.6: %s", c)
		}
	}
}

// TestPipelineSSHTooOld verifies that OpenSSH < 9.0 is rejected because it
// has no post-quantum key exchange at all.
func TestPipelineSSHTooOld(t *testing.T) {
	tmp := t.TempDir()
	sshd := filepath.Join(tmp, "sshd")
	initBin := filepath.Join(tmp, "dockervm-init")
	writeGuestELF(t, sshd)
	writeGuestELF(t, initBin)
	fake := &runner.Fake{
		Outputs: map[string][]byte{
			cmdKey("docker", "image", "inspect", "img"):                                 []byte(`[{}]`),
			cmdKey("docker", "image", "inspect", "img", "--format", "{{json .Config}}"): []byte(`{"Cmd":["/bin/app"]}`),
			ssh.VersionCommand(sshd).String():                                           []byte("OpenSSH_8.9p1\n"),
		},
	}
	_, err := Run(context.Background(), Options{
		Image:           "img",
		OutputDir:       filepath.Join(tmp, "out"),
		DiskSize:        128 << 20,
		ESPSize:         32 << 20,
		Formats:         []string{"raw"},
		KernelPath:      filepath.Join(tmp, "vmlinuz"),
		SystemdBootPath: filepath.Join(tmp, "boot.efi"),
		InitBinaryPath:  initBin,
		BusyboxPath:     filepath.Join(tmp, "busybox"),
		SSH:             true,
		SSHDPath:        sshd,
		NetworkMode:     "none",
		Extraction:      ExtractionPlain,
		R:               fake,
	})
	if err == nil || !strings.Contains(err.Error(), "too old") {
		t.Errorf("expected too-old OpenSSH error, got %v", err)
	}
}

// TestPipelineNetworkNoneWithoutBusybox verifies that networking can be
// disabled entirely, in which case busybox is optional.
func TestPipelineNetworkNoneWithoutBusybox(t *testing.T) {
	tmp := t.TempDir()
	kernel := filepath.Join(tmp, "vmlinuz")
	systemdBoot := filepath.Join(tmp, "boot.efi")
	initBin := filepath.Join(tmp, "dockervm-init")
	writeFile(t, kernel, "k")
	writeFile(t, systemdBoot, "b")
	writeGuestELF(t, initBin)

	fake := &runner.Fake{
		Outputs: map[string][]byte{
			cmdKey("docker", "image", "inspect", "img"):                                 []byte(`[{}]`),
			cmdKey("docker", "image", "inspect", "img", "--format", "{{json .Config}}"): []byte(`{"Cmd":["/bin/app"]}`),
		},
	}
	// No BusyboxPath and no busybox on this host's candidate paths is
	// environment-dependent, so point --busybox at a missing file: with
	// network=none the build must still succeed.
	res, err := Run(context.Background(), Options{
		Image:           "img",
		OutputDir:       filepath.Join(tmp, "out"),
		DiskSize:        128 << 20,
		ESPSize:         32 << 20,
		Formats:         []string{"raw"},
		KernelPath:      kernel,
		SystemdBootPath: systemdBoot,
		InitBinaryPath:  initBin,
		BusyboxPath:     filepath.Join(tmp, "missing-busybox"),
		NetworkMode:     "none",
		Extraction:      ExtractionPlain,
		R:               fake,
	})
	if err != nil {
		t.Fatalf("Run with network=none and no busybox: %v", err)
	}
	if res.Manifest.BusyboxIncluded {
		t.Error("BusyboxIncluded should be false")
	}
	if res.Manifest.NetworkMode != "none" {
		t.Errorf("NetworkMode = %q", res.Manifest.NetworkMode)
	}
}

func TestRuntimeWarnings(t *testing.T) {
	for _, tc := range []struct {
		name         string
		opts         Options
		rootPassword string
		want         []string
		notWant      []string
	}{
		{
			name:    "ssh without any auth method warns about lockout and shared host keys",
			opts:    Options{SSH: true},
			want:    []string{"shares the same host keys", "nobody will be able to log in"},
			notWant: []string{"password auth is enabled"},
		},
		{
			name:    "ssh with authorized key: no lockout warning",
			opts:    Options{SSH: true, SSHAuthorizedKeys: []string{"ssh-ed25519 AAAA x"}},
			want:    []string{"shares the same host keys"},
			notWant: []string{"nobody will be able to log in"},
		},
		{
			name:         "ssh with root password: no lockout warning",
			opts:         Options{SSH: true},
			rootPassword: "secret",
			notWant:      []string{"nobody will be able to log in"},
		},
		{
			name: "password auth without password warns",
			opts: Options{SSH: true, SSHPasswordAuth: true, SSHAuthorizedKeys: []string{"k"}},
			want: []string{"password auth is enabled but no root password"},
		},
		{
			name: "empty password file warns",
			opts: Options{RootPasswordFile: "/tmp/empty.txt"},
			want: []string{"empty; no root password will be set"},
		},
		{
			name:    "no ssh and no password file: no warnings",
			opts:    Options{},
			notWant: []string{"SSH", "root password"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := runtimeWarnings(tc.opts, tc.rootPassword)
			joined := strings.Join(w, "\n")
			for _, want := range tc.want {
				if !strings.Contains(joined, want) {
					t.Errorf("warnings missing %q:\n%s", want, joined)
				}
			}
			for _, notWant := range tc.notWant {
				if strings.Contains(joined, notWant) {
					t.Errorf("warnings unexpectedly contain %q:\n%s", notWant, joined)
				}
			}
		})
	}
}

// TestPipelineAArch64 verifies a full aarch64 build: arch-appropriate ELF
// fixtures are accepted, the manifest records the arch, the kernel cmdline
// uses ttyAMA0, and the ESP bootloader lands at BOOTAA64.EFI.
func TestPipelineAArch64(t *testing.T) {
	tmp := t.TempDir()
	kernel := filepath.Join(tmp, "Image")
	systemdBoot := filepath.Join(tmp, "systemd-bootaa64.efi")
	initBin := filepath.Join(tmp, "dockervm-init")
	busyboxBin := filepath.Join(tmp, "busybox")
	writeFile(t, kernel, "fake-kernel")
	writeFile(t, systemdBoot, "fake-boot")
	testutil.WriteTestELFMachine(t, initBin, 1, 183) // EM_AARCH64
	testutil.WriteTestELFMachine(t, busyboxBin, 1, 183)

	fake := &runner.Fake{
		Outputs: map[string][]byte{
			cmdKey("docker", "image", "inspect", "img", "--format", "{{json .Config}}"): []byte(`{"Cmd":["/bin/app"]}`),
		},
	}
	res, err := Run(context.Background(), Options{
		Image:           "img",
		Arch:            "aarch64",
		OutputDir:       filepath.Join(tmp, "out"),
		DiskSize:        128 << 20,
		ESPSize:         32 << 20,
		Formats:         []string{"raw"},
		KernelPath:      kernel,
		SystemdBootPath: systemdBoot,
		InitBinaryPath:  initBin,
		BusyboxPath:     busyboxBin,
		Extraction:      ExtractionPlain,
		R:               fake,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Manifest.Arch != "aarch64" {
		t.Errorf("manifest Arch = %q, want aarch64", res.Manifest.Arch)
	}
	if !strings.Contains(res.Manifest.KernelCmdline, "console=ttyAMA0") {
		t.Errorf("aarch64 cmdline missing console=ttyAMA0: %q", res.Manifest.KernelCmdline)
	}
	var foundAA64, foundX64 bool
	for _, c := range fake.Commands() {
		if strings.Contains(c, "::/EFI/BOOT/BOOTAA64.EFI") {
			foundAA64 = true
		}
		if strings.Contains(c, "BOOTX64.EFI") {
			foundX64 = true
		}
	}
	if !foundAA64 {
		t.Error("no mcopy of the aarch64 bootloader (BOOTAA64.EFI) found")
	}
	if foundX64 {
		t.Error("aarch64 build must not place BOOTX64.EFI")
	}
}

func TestPipelineArchMismatch(t *testing.T) {
	tmp := t.TempDir()
	initBin := filepath.Join(tmp, "dockervm-init")
	testutil.WriteTestELF(t, initBin, 1) // x86-64 binary
	fake := &runner.Fake{
		Outputs: map[string][]byte{
			cmdKey("docker", "image", "inspect", "img", "--format", "{{json .Config}}"): []byte(`{"Cmd":["/bin/app"]}`),
		},
	}
	_, err := Run(context.Background(), Options{
		Image:           "img",
		Arch:            "aarch64",
		OutputDir:       filepath.Join(tmp, "out"),
		DiskSize:        128 << 20,
		ESPSize:         32 << 20,
		Formats:         []string{"raw"},
		KernelPath:      filepath.Join(tmp, "Image"),
		SystemdBootPath: filepath.Join(tmp, "boot.efi"),
		InitBinaryPath:  initBin,
		NetworkMode:     "none",
		Extraction:      ExtractionPlain,
		R:               fake,
	})
	if err == nil || !strings.Contains(err.Error(), "arch mismatch") {
		t.Errorf("expected arch mismatch error, got %v", err)
	}
}

func TestPipelineProgressOutput(t *testing.T) {
	tmp := t.TempDir()
	kernel := filepath.Join(tmp, "vmlinuz")
	systemdBoot := filepath.Join(tmp, "boot.efi")
	initBin := filepath.Join(tmp, "dockervm-init")
	writeFile(t, kernel, "k")
	writeFile(t, systemdBoot, "b")
	writeGuestELF(t, initBin)
	var progress strings.Builder
	fake := &runner.Fake{
		Outputs: map[string][]byte{
			cmdKey("docker", "image", "inspect", "img", "--format", "{{json .Config}}"): []byte(`{"Cmd":["/bin/app"]}`),
		},
	}
	_, err := Run(context.Background(), Options{
		Image:           "img",
		OutputDir:       filepath.Join(tmp, "out"),
		DiskSize:        128 << 20,
		ESPSize:         32 << 20,
		Formats:         []string{"raw"},
		KernelPath:      kernel,
		SystemdBootPath: systemdBoot,
		InitBinaryPath:  initBin,
		NetworkMode:     "none",
		Extraction:      ExtractionPlain,
		R:               fake,
		Progress:        &progress,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	out := progress.String()
	for _, want := range []string{"==> ensuring docker image", "==> exporting root filesystem", "==> building disk image", "build finished in"} {
		if !strings.Contains(out, want) {
			t.Errorf("progress output missing %q:\n%s", want, out)
		}
	}
}

func TestPipelineProgressFailure(t *testing.T) {
	tmp := t.TempDir()
	initBin := filepath.Join(tmp, "dockervm-init")
	writeGuestELF(t, initBin)
	var progress strings.Builder
	fake := &runner.Fake{
		Errors: map[string]error{
			cmdKey("docker", "image", "inspect", "img"): fmt.Errorf("daemon not running"),
		},
	}
	_, err := Run(context.Background(), Options{
		Image:          "img",
		OutputDir:      filepath.Join(tmp, "out"),
		DiskSize:       128 << 20,
		ESPSize:        32 << 20,
		Formats:        []string{"raw"},
		InitBinaryPath: initBin,
		NetworkMode:    "none",
		Extraction:     ExtractionPlain,
		R:              fake,
		Progress:       &progress,
	})
	if err == nil {
		t.Fatal("expected build error")
	}
	out := progress.String()
	if !strings.Contains(out, "build failed after") {
		t.Errorf("failure progress missing 'build failed after':\n%s", out)
	}
	if strings.Contains(out, "build finished") {
		t.Errorf("failed build must not print 'build finished':\n%s", out)
	}
}

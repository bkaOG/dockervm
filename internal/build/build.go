// Package build orchestrates the full Dockerfile/image → VM image pipeline.
package build

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bkaOG/dockervm/internal/arch"
	"github.com/bkaOG/dockervm/internal/boot"
	"github.com/bkaOG/dockervm/internal/busybox"
	"github.com/bkaOG/dockervm/internal/disk"
	"github.com/bkaOG/dockervm/internal/docker"
	"github.com/bkaOG/dockervm/internal/initconfig"
	"github.com/bkaOG/dockervm/internal/manifest"
	"github.com/bkaOG/dockervm/internal/rootpw"
	"github.com/bkaOG/dockervm/internal/runner"
	"github.com/bkaOG/dockervm/internal/size"
	"github.com/bkaOG/dockervm/internal/ssh"
)

// ExtractionMode controls how the exported rootfs tar is unpacked.
type ExtractionMode string

const (
	// ExtractionAuto picks root, fakeroot, or plain based on the environment.
	ExtractionAuto ExtractionMode = "auto"
	// ExtractionRoot extracts with tar --same-owner (requires root).
	ExtractionRoot ExtractionMode = "root"
	// ExtractionFakeroot extracts under fakeroot and replays the recorded
	// ownership into mkfs.ext4 (rootless, recommended).
	ExtractionFakeroot ExtractionMode = "fakeroot"
	// ExtractionPlain extracts without preserving ownership (rootless
	// fallback; all files end up owned by the build user).
	ExtractionPlain ExtractionMode = "plain"
)

// Options configures one pipeline run.
type Options struct {
	// Exactly one of Dockerfile or Image must be set.
	Dockerfile string
	ContextDir string // build context; defaults to the Dockerfile's directory
	Image      string // existing image reference
	Tag        string // tag applied when building from a Dockerfile

	OutputDir string
	Arch      arch.Arch // target architecture; empty = build host's arch
	DiskSize  int64     // total virtual disk size in bytes
	ESPSize   int64     // EFI system partition size in bytes
	Formats   []string  // subset of {"raw", "qcow2"}

	KernelPath      string // explicit kernel; empty = autodetect
	InitramfsPath   string // optional initramfs
	SystemdBootPath string // explicit systemd-bootx64.efi; empty = autodetect
	InitBinaryPath  string // dockervm-init binary; empty = autodetect
	ExtraCmdline    []string

	// Guest runtime behavior:
	NetworkMode string   // dhcp (default), static, or none
	StaticIP    string   // CIDR for static mode, e.g. 10.0.0.5/24
	Gateway     string   // static mode default gateway
	DNS         []string // static mode nameservers
	Hostname    string   // guest hostname; default "dockervm"
	Restart     string   // always, on-failure (default), or no
	MaxRetries  int      // restart cap; 0 = unlimited
	BackoffMs   int64    // base restart backoff; default 1000
	BusyboxPath string   // explicit busybox; empty = autodetect

	// SSH access (OpenSSH with post-quantum key exchange):
	SSH               bool     // enable the OpenSSH server in the guest
	SSHPort           int      // SSH port; default 22
	SSHPasswordAuth   bool     // allow password logins over SSH (default: keys only)
	SSHAuthorizedKeys []string // root authorized keys
	SSHDPath          string   // explicit sshd on the build host; empty = autodetect
	SSHDSessionPath   string   // explicit sshd-session; empty = autodetect
	SSHKeygenPath     string   // explicit ssh-keygen; empty = autodetect
	RootPassword      string   // root password (hashed into /etc/shadow)
	RootPasswordFile  string   // read the root password from this file instead
	OpenSSLPath       string   // openssl binary for password hashing; empty = PATH lookup

	Extraction ExtractionMode

	R        runner.Runner
	Stdout   io.Writer // streaming output of docker build/pull
	Progress io.Writer // step transitions ("==> ...") for humans; nil = quiet
}

// Result summarizes a successful build.
type Result struct {
	Manifest *manifest.Manifest
	ImageRef string
}

// Run executes the pipeline.
func Run(ctx context.Context, opts Options) (*Result, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	a, err := arch.Parse(string(opts.Arch))
	if err != nil {
		return nil, err
	}
	opts.Arch = a
	opts.setDefaults()
	if err := validateRuntimeOpts(opts); err != nil {
		return nil, err
	}
	r := opts.R
	if r == nil {
		r = runner.Exec{}
	}

	// progress emits human-oriented step transitions to opts.Progress
	// (stderr in the CLI). Unlike slog Info logs these are visible by
	// default so long builds never look hung; pass --quiet to suppress.
	t0 := time.Now()
	step := func(format string, args ...any) {
		if opts.Progress != nil {
			fmt.Fprintf(opts.Progress, "==> "+format+"\n", args...)
		}
	}
	ok := false
	defer func() {
		if opts.Progress == nil {
			return
		}
		elapsed := time.Since(t0).Round(time.Millisecond)
		if ok {
			fmt.Fprintf(opts.Progress, "build finished in %s\n", elapsed)
		} else {
			fmt.Fprintf(opts.Progress, "build failed after %s\n", elapsed)
		}
	}()

	tmp, err := os.MkdirTemp("", "dockervm-build-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)

	dc := &docker.Client{R: r, Stdout: opts.Stdout}

	step("ensuring docker image (image=%s dockerfile=%s)", opts.Image, opts.Dockerfile)
	slog.Info("ensuring docker image", "dockerfile", opts.Dockerfile, "image", opts.Image)
	imageRef, err := ensureImage(ctx, dc, opts)
	if err != nil {
		return nil, err
	}
	step("inspecting image config (%s)", imageRef)
	slog.Info("inspecting image config", "image", imageRef)

	imgCfg, err := dc.InspectConfig(ctx, imageRef)
	if err != nil {
		return nil, err
	}
	initCfg := initconfig.Config{
		Entrypoint: imgCfg.Entrypoint,
		Cmd:        imgCfg.Cmd,
		Env:        imgCfg.Env,
		WorkingDir: imgCfg.WorkingDir,
		User:       imgCfg.User,
		Hostname:   opts.Hostname,
		Network: initconfig.NetworkConfig{
			Mode:    opts.NetworkMode,
			Address: opts.StaticIP,
			Gateway: opts.Gateway,
			DNS:     opts.DNS,
		},
		Restart: initconfig.RestartPolicy{
			Policy:     opts.Restart,
			MaxRetries: opts.MaxRetries,
			BackoffMs:  opts.BackoffMs,
		},
		SSH: initconfig.SSHConfig{
			Enabled:      opts.SSH,
			Port:         opts.SSHPort,
			PasswordAuth: opts.SSHPasswordAuth,
		},
	}
	if err := initCfg.Validate(); err != nil {
		return nil, err
	}

	tarPath := filepath.Join(tmp, "rootfs.tar")
	step("exporting root filesystem (%s)", imageRef)
	slog.Info("exporting root filesystem", "image", imageRef)
	cleanup, err := dc.ExportRootfs(ctx, imageRef, tarPath)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	rootfsDir := filepath.Join(tmp, "rootfs")
	step("extracting root filesystem")
	mode, fakerootState, warnings, err := extractRootfs(ctx, r, opts.Extraction, tarPath, rootfsDir, tmp)
	if err != nil {
		return nil, err
	}
	slog.Info("extracted root filesystem", "mode", mode)

	step("installing dockervm-init and guest config")
	initBin, err := findInitBinary(opts.InitBinaryPath)
	if err != nil {
		return nil, err
	}
	if err := arch.CheckBinaryArch(initBin, a); err != nil {
		return nil, fmt.Errorf("init binary arch mismatch: %w (pass --init-binary with an %s dockervm-init, e.g. from the matching dist tarball)", err, a)
	}
	if err := injectRootfs(rootfsDir, initCfg, initBin); err != nil {
		return nil, err
	}

	// busybox provides the guest shell and the network tooling. It is
	// required unless networking is disabled.
	busyboxIncluded := false
	step("locating busybox for the guest")
	bbPath, bbStatic, bbErr := busybox.Find(opts.BusyboxPath)
	switch {
	case bbErr != nil && opts.NetworkMode != "none":
		return nil, fmt.Errorf("guest networking needs busybox: %w (or build with --network none)", bbErr)
	case bbErr == nil:
		if err := arch.CheckBinaryArch(bbPath, a); err != nil {
			return nil, fmt.Errorf("busybox arch mismatch: %w (pass --busybox with a static %s busybox)", err, a)
		}
		// Only symlink applets the binary actually provides (avoids dangling
		// links for reduced busybox builds); fall back to the full curated
		// set when the query fails.
		applets := busybox.ListApplets(ctx, r, bbPath)
		if err := busybox.Inject(rootfsDir, bbPath, applets); err != nil {
			return nil, err
		}
		busyboxIncluded = true
		if !bbStatic {
			warnings = append(warnings, fmt.Sprintf("busybox at %s is not a static ELF binary; shell and guest networking may fail inside the VM — install busybox-static", bbPath))
		}
	}

	// SSH access via OpenSSH with post-quantum key exchange.
	sshEnabled := false
	sshVersion := ""
	if opts.SSH {
		step("installing OpenSSH server (post-quantum KEX)")
		sshdPath, err := ssh.FindSSHD(opts.SSHDPath)
		if err != nil {
			return nil, fmt.Errorf("SSH requested: %w", err)
		}
		if err := arch.CheckBinaryArch(sshdPath, a); err != nil {
			return nil, fmt.Errorf("sshd arch mismatch: %w (cross-arch SSH injection is not supported; build on a %s host or disable --ssh)", err, a)
		}
		major, minor, err := ssh.CheckVersion(ctx, r, sshdPath)
		if err != nil {
			return nil, err
		}
		sshVersion = fmt.Sprintf("%d.%d", major, minor)
		// sshd-session only exists on OpenSSH >= 10 (split from the listener).
		sessionPath := ""
		if ssh.NeedsSession(major) {
			sessionPath, err = ssh.FindSSHDSession(opts.SSHDSessionPath, sshdPath)
			if err != nil {
				return nil, err
			}
		}
		keygenPath, err := ssh.FindKeygen(opts.SSHKeygenPath)
		if err != nil {
			return nil, err
		}
		installer := &ssh.Installer{R: r}
		if err := installer.Inject(ctx, rootfsDir, ssh.InjectOptions{
			SSHDPath:        sshdPath,
			SSHDSessionPath: sessionPath,
			KeygenPath:      keygenPath,
			Major:           major,
			Minor:           minor,
			Config:          initCfg.SSH,
			AuthorizedKeys:  opts.SSHAuthorizedKeys,
		}); err != nil {
			return nil, err
		}
		sshEnabled = true
	}

	// Root password (hashed into /etc/shadow; plaintext never written).
	rootPasswordSet := false
	step("resolving root password")
	rootPassword, err := resolveRootPassword(opts)
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, runtimeWarnings(opts, rootPassword)...)
	if rootPassword != "" {
		setter := &rootpw.Setter{R: r, OpenSSLPath: opts.OpenSSLPath}
		if err := setter.Set(ctx, rootfsDir, rootPassword); err != nil {
			return nil, fmt.Errorf("set root password: %w", err)
		}
		rootPasswordSet = true
	}

	step("locating boot ingredients (kernel, systemd-boot) for %s", a)
	kernelPath, err := boot.FindKernel(opts.KernelPath, a)
	if err != nil {
		return nil, err
	}
	systemdBootPath, err := boot.FindSystemdBoot(opts.SystemdBootPath, a)
	if err != nil {
		return nil, err
	}
	var initramfsPath string
	if opts.InitramfsPath != "" {
		if st, err := os.Stat(opts.InitramfsPath); err != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("initramfs not found at %s", opts.InitramfsPath)
		}
		initramfsPath = opts.InitramfsPath
	}

	diskUUID, err := disk.NewUUID()
	if err != nil {
		return nil, err
	}
	espUUID, err := disk.NewUUID()
	if err != nil {
		return nil, err
	}
	rootUUID, err := disk.NewUUID()
	if err != nil {
		return nil, err
	}
	layout, err := disk.ComputeLayout(opts.DiskSize, opts.ESPSize, diskUUID, espUUID, rootUUID)
	if err != nil {
		return nil, err
	}

	cmdline := boot.KernelCmdline(layout.RootPARTUUID(), opts.ExtraCmdline, a)

	loaderConfPath := filepath.Join(tmp, "loader.conf")
	if err := os.WriteFile(loaderConfPath, []byte(boot.LoaderConf()), 0o644); err != nil {
		return nil, err
	}
	entryTarget := ""
	if initramfsPath != "" {
		entryTarget = boot.ESPInitramfs
	}
	entryConfPath := filepath.Join(tmp, "dockervm.conf")
	if err := os.WriteFile(entryConfPath, []byte(boot.EntryConf(cmdline, entryTarget)), 0o644); err != nil {
		return nil, err
	}

	espFiles := []disk.ESPFile{
		{Source: systemdBootPath, Target: a.ESPBootPath()},
		{Source: kernelPath, Target: boot.ESPKernel},
		{Source: loaderConfPath, Target: boot.ESPLoaderConf},
		{Source: entryConfPath, Target: boot.ESPEntryConf},
	}
	if initramfsPath != "" {
		espFiles = append(espFiles, disk.ESPFile{Source: initramfsPath, Target: boot.ESPInitramfs})
	}

	if err := os.MkdirAll(opts.OutputDir, 0o755); err != nil {
		return nil, err
	}
	rawPath := filepath.Join(opts.OutputDir, "disk.img")
	qcow2Path := ""
	for _, f := range opts.Formats {
		if f == "qcow2" {
			qcow2Path = filepath.Join(opts.OutputDir, "disk.qcow2")
		}
	}

	builder := &disk.Builder{R: r}
	step("building disk image (%s, %s)", rawPath, size.Format(layout.TotalBytes))
	slog.Info("building disk image", "path", rawPath, "size", layout.TotalBytes, "esp", layout.ESPBytes)
	if err := builder.Build(ctx, disk.ImageSpec{
		Path:          rawPath,
		Layout:        layout,
		RootfsDir:     rootfsDir,
		ESPFiles:      espFiles,
		QCOW2Path:     qcow2Path,
		FakerootState: fakerootState,
	}); err != nil {
		return nil, err
	}

	files := map[string]string{"raw": "disk.img", "kernel": "vmlinuz"}
	if err := copyFile(kernelPath, filepath.Join(opts.OutputDir, "vmlinuz")); err != nil {
		return nil, fmt.Errorf("copy kernel: %w", err)
	}
	if initramfsPath != "" {
		if err := copyFile(initramfsPath, filepath.Join(opts.OutputDir, "initramfs.img")); err != nil {
			return nil, fmt.Errorf("copy initramfs: %w", err)
		}
		files["initramfs"] = "initramfs.img"
	}
	if qcow2Path != "" {
		files["qcow2"] = "disk.qcow2"
	}

	step("writing manifest")
	m := &manifest.Manifest{
		CreatedAt:          time.Now().UTC(),
		SourceImage:        imageRef,
		Arch:               string(a),
		DiskSizeBytes:      layout.TotalBytes,
		ESPBytes:           layout.ESPBytes,
		Formats:            opts.Formats,
		Files:              files,
		RootPARTUUID:       layout.RootPARTUUID(),
		KernelCmdline:      cmdline,
		OwnershipPreserved: mode != ExtractionPlain,
		Warnings:           warnings,
		NetworkMode:        opts.NetworkMode,
		Hostname:           opts.Hostname,
		RestartPolicy:      opts.Restart,
		BusyboxIncluded:    busyboxIncluded,
		SSHEnabled:         sshEnabled,
		SSHPort:            opts.SSHPort,
		SSHPasswordAuth:    opts.SSHPasswordAuth,
		SSHServerVersion:   sshVersion,
		RootPasswordSet:    rootPasswordSet,
	}
	for _, p := range imgCfg.Ports() {
		m.Ports = append(m.Ports, manifest.Port{Number: p.Number, Proto: p.Proto})
	}
	if err := manifest.Save(opts.OutputDir, m); err != nil {
		return nil, err
	}
	for _, w := range warnings {
		slog.Warn("build warning", "warning", w)
	}
	slog.Info("build complete", "output", opts.OutputDir, "image", imageRef)
	ok = true
	return &Result{Manifest: m, ImageRef: imageRef}, nil
}

// setDefaults applies the default guest runtime behavior.
func (o *Options) setDefaults() {
	if o.NetworkMode == "" {
		o.NetworkMode = "dhcp"
	}
	if o.Restart == "" {
		o.Restart = "on-failure"
	}
	if o.Hostname == "" {
		o.Hostname = "dockervm"
	}
	if o.BackoffMs == 0 {
		o.BackoffMs = 1000
	}
	if o.SSHPort == 0 {
		o.SSHPort = 22
	}
}

// validateRuntimeOpts validates the guest networking and restart options.
func validateRuntimeOpts(o Options) error {
	switch o.NetworkMode {
	case "dhcp", "none":
	case "static":
		if o.StaticIP == "" {
			return fmt.Errorf("static networking requires a static IP (CIDR, e.g. 10.0.0.5/24)")
		}
		if _, _, err := net.ParseCIDR(o.StaticIP); err != nil {
			return fmt.Errorf("invalid static IP %q: %w", o.StaticIP, err)
		}
		if o.Gateway != "" && net.ParseIP(o.Gateway) == nil {
			return fmt.Errorf("invalid gateway %q", o.Gateway)
		}
		for _, d := range o.DNS {
			if net.ParseIP(d) == nil {
				return fmt.Errorf("invalid DNS server %q", d)
			}
		}
	default:
		return fmt.Errorf("invalid network mode %q (want dhcp, static, or none)", o.NetworkMode)
	}
	switch o.Restart {
	case "always", "on-failure", "no":
	default:
		return fmt.Errorf("invalid restart policy %q (want always, on-failure, or no)", o.Restart)
	}
	if o.MaxRetries < 0 {
		return fmt.Errorf("max retries must be >= 0")
	}
	if o.RootPassword != "" && o.RootPasswordFile != "" {
		return fmt.Errorf("RootPassword and RootPasswordFile are mutually exclusive")
	}
	if o.SSHPasswordAuth && !o.SSH {
		return fmt.Errorf("SSHPasswordAuth requires SSH to be enabled")
	}
	if o.SSHPort < 0 || o.SSHPort > 65535 {
		return fmt.Errorf("invalid SSH port %d", o.SSHPort)
	}
	return nil
}

func (o Options) validate() error {
	if (o.Dockerfile == "") == (o.Image == "") {
		return fmt.Errorf("exactly one of Dockerfile or Image must be set")
	}
	if o.OutputDir == "" {
		return fmt.Errorf("OutputDir is required")
	}
	if o.DiskSize <= 0 {
		return fmt.Errorf("DiskSize must be positive")
	}
	if o.ESPSize <= 0 {
		return fmt.Errorf("ESPSize must be positive")
	}
	if len(o.Formats) == 0 {
		return fmt.Errorf("at least one output format is required")
	}
	for _, f := range o.Formats {
		if f != "raw" && f != "qcow2" {
			return fmt.Errorf("unknown format %q (want raw or qcow2)", f)
		}
	}
	return nil
}

func ensureImage(ctx context.Context, dc *docker.Client, opts Options) (string, error) {
	if opts.Image != "" {
		if err := dc.EnsureImage(ctx, opts.Image); err != nil {
			return "", err
		}
		return opts.Image, nil
	}
	tag := opts.Tag
	if tag == "" {
		tag = "dockervm-build:latest"
	}
	contextDir := opts.ContextDir
	if contextDir == "" {
		contextDir = filepath.Dir(opts.Dockerfile)
	}
	if err := dc.Build(ctx, tag, opts.Dockerfile, contextDir); err != nil {
		return "", fmt.Errorf("docker build: %w", err)
	}
	return tag, nil
}

// runtimeWarnings returns the warnings derived from the guest runtime
// options (SSH key sharing, SSH lockout, empty password file). Kept separate
// from Run so the warning logic is unit-testable without the pipeline.
func runtimeWarnings(opts Options, rootPassword string) []string {
	var w []string
	if opts.SSH {
		w = append(w, "SSH host keys are generated at build time; every VM started from this image shares the same host keys (per-boot host keys are future work) — store and distribute the image accordingly")
		if opts.SSHPasswordAuth && opts.RootPassword == "" && opts.RootPasswordFile == "" {
			w = append(w, "SSH password auth is enabled but no root password was set; only key-based logins will work")
		}
		if len(opts.SSHAuthorizedKeys) == 0 && rootPassword == "" {
			w = append(w, "SSH is enabled but no authorized keys and no root password are configured; nobody will be able to log in — pass --ssh-authorized-key or --root-password[-file]")
		}
	}
	if opts.RootPasswordFile != "" && rootPassword == "" {
		w = append(w, fmt.Sprintf("root password file %s is empty; no root password will be set", opts.RootPasswordFile))
	}
	return w
}

// resolveRootPassword returns the root password from the option or its
// file, trimming a single trailing newline from file content.
func resolveRootPassword(opts Options) (string, error) {
	if opts.RootPassword != "" {
		return opts.RootPassword, nil
	}
	if opts.RootPasswordFile == "" {
		return "", nil
	}
	data, err := os.ReadFile(opts.RootPasswordFile)
	if err != nil {
		return "", fmt.Errorf("read root password file: %w", err)
	}
	return strings.TrimSuffix(string(data), "\n"), nil
}

// extractRootfs unpacks the exported tar into rootfsDir and returns the
// effective extraction mode plus an optional fakeroot state file to pass to
// mkfs.ext4.
func extractRootfs(ctx context.Context, r runner.Runner, mode ExtractionMode, tarPath, rootfsDir, tmpDir string) (ExtractionMode, string, []string, error) {
	if mode == "" || mode == ExtractionAuto {
		switch {
		case os.Geteuid() == 0:
			mode = ExtractionRoot
		case lookPath("fakeroot") != "":
			mode = ExtractionFakeroot
		default:
			mode = ExtractionPlain
		}
	}
	if err := os.MkdirAll(rootfsDir, 0o755); err != nil {
		return "", "", nil, err
	}
	if lookPath("tar") == "" {
		return "", "", nil, fmt.Errorf("tar binary not found in PATH")
	}

	var warnings []string
	statePath := ""
	var cmd runner.Command
	switch mode {
	case ExtractionRoot:
		cmd = runner.Command{Name: "tar", Args: []string{"-xf", tarPath, "-C", rootfsDir, "--same-owner", "--numeric-owner"}}
	case ExtractionFakeroot:
		statePath = filepath.Join(tmpDir, "fakeroot.state")
		cmd = runner.Command{Name: "fakeroot", Args: []string{"-s", statePath, "tar", "-xf", tarPath, "-C", rootfsDir, "--same-owner", "--numeric-owner"}}
	case ExtractionPlain:
		cmd = runner.Command{Name: "tar", Args: []string{"-xf", tarPath, "-C", rootfsDir}}
		warnings = append(warnings, "rootfs extracted without ownership preservation (all files owned by the build user); install fakeroot or build as root for faithful ownership")
	default:
		return "", "", nil, fmt.Errorf("unknown extraction mode %q", mode)
	}
	if err := r.Run(ctx, cmd, nil); err != nil {
		return "", "", nil, fmt.Errorf("extract rootfs: %w", err)
	}
	return mode, statePath, warnings, nil
}

// injectRootfs writes /dockervm/config.json and installs the init binary at
// /dockervm-init inside the rootfs.
func injectRootfs(rootfsDir string, cfg initconfig.Config, initBin string) error {
	if err := initconfig.Write(rootfsDir, cfg); err != nil {
		return fmt.Errorf("write init config: %w", err)
	}
	dest := filepath.Join(rootfsDir, "dockervm-init")
	if err := copyFile(initBin, dest); err != nil {
		return fmt.Errorf("install init binary: %w", err)
	}
	if err := os.Chmod(dest, 0o755); err != nil {
		return err
	}
	return nil
}

// findInitBinary locates the dockervm-init binary: explicit flag, next to
// the running executable, then PATH.
func findInitBinary(explicit string) (string, error) {
	if explicit != "" {
		if st, err := os.Stat(explicit); err == nil && st.Mode().IsRegular() {
			return explicit, nil
		}
		return "", fmt.Errorf("init binary not found at %s", explicit)
	}
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), "dockervm-init")
		if st, err := os.Stat(candidate); err == nil && st.Mode().IsRegular() {
			return candidate, nil
		}
	}
	if p, err := exec.LookPath("dockervm-init"); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("dockervm-init binary not found; build it with `make build` or pass --init-binary")
}

func lookPath(file string) string {
	p, err := exec.LookPath(file)
	if err != nil {
		return ""
	}
	return p
}

// copyFile copies src to dst, streaming the content and preserving the
// source's permission bits.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, st.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Summarize renders a human-readable summary of a build result.
func (r *Result) Summarize() string {
	m := r.Manifest
	var b strings.Builder
	fmt.Fprintf(&b, "built VM image from %s\n", r.ImageRef)
	fmt.Fprintf(&b, "  arch:       %s\n", m.Arch)
	fmt.Fprintf(&b, "  disk size:  %s\n", size.Format(m.DiskSizeBytes))
	fmt.Fprintf(&b, "  formats:    %s\n", strings.Join(m.Formats, ", "))
	fmt.Fprintf(&b, "  root=PARTUUID=%s\n", m.RootPARTUUID)
	if !m.OwnershipPreserved {
		fmt.Fprintf(&b, "  WARNING: file ownership was not preserved; see manifest warnings\n")
	}
	return b.String()
}

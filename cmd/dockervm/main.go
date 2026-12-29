// Command dockervm turns Docker images into tiny bootable VM images for KVM,
// Nomad, and Proxmox. See docs/design.md for the architecture.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/bkaOG/dockervm/internal/boot"
	"github.com/bkaOG/dockervm/internal/build"
	"github.com/bkaOG/dockervm/internal/config"
	"github.com/bkaOG/dockervm/internal/help"
	"github.com/bkaOG/dockervm/internal/logging"
	"github.com/bkaOG/dockervm/internal/manifest"
	"github.com/bkaOG/dockervm/internal/nomad"
	"github.com/bkaOG/dockervm/internal/proxmox"
	"github.com/bkaOG/dockervm/internal/qemu"
	"github.com/bkaOG/dockervm/internal/size"
)

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var code int
	switch os.Args[1] {
	case "build":
		code = cmdBuild(os.Args[2:])
	case "run":
		code = cmdRun(os.Args[2:])
	case "nomad":
		code = cmdNomad(os.Args[2:])
	case "proxmox":
		code = cmdProxmox(os.Args[2:])
	case "version", "--version", "-version":
		fmt.Printf("dockervm %s\n", version)
	case "help", "--help", "-h":
		code = cmdHelp(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		usage()
		code = 2
	}
	os.Exit(code)
}

func usage() {
	fmt.Fprintf(os.Stderr, `dockervm %s — turn Docker images into tiny VM images

Usage:
  dockervm build  (-f Dockerfile | --image REF) -o DIR [flags]
  dockervm run    DIR [flags]
  dockervm nomad  DIR --artifact-url URL [flags]   (prints job HCL)
  dockervm proxmox DIR --vmid N [flags]            (prints import script)
  dockervm help   [command|config] [--format text|markdown|json] [--llm]
  dockervm version

All commands accept --config FILE (YAML); values in ./dockervm.yaml are used
as defaults when present, and explicit flags always override the config file.

Run "dockervm help <command>" for detailed help, "dockervm help config" for
the config file reference, or "dockervm help --llm" for the complete
LLM-optimized documentation.
`, version)
}

// loadConfigFor pre-scans args for --config and loads the YAML config file.
// Without an explicit flag, ./dockervm.yaml or ./dockervm.yml is used when
// present. Returns an empty config when no file applies.
func loadConfigFor(args []string) (*config.File, string, error) {
	path := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--config" || a == "-config":
			if i+1 < len(args) {
				path = args[i+1]
			}
		case strings.HasPrefix(a, "--config=") || strings.HasPrefix(a, "-config="):
			path = a[strings.Index(a, "=")+1:]
		}
	}
	if path == "" {
		path = config.Discover()
	}
	if path == "" {
		return &config.File{}, "", nil
	}
	f, err := config.Load(path)
	if err != nil {
		return nil, path, err
	}
	return f, path, nil
}

// Default helpers: config values become flag defaults; empty/nil means
// "unset" and the built-in default applies.
func strDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func intDefault(v *int, def int) int {
	if v == nil {
		return def
	}
	return *v
}

func boolDefault(v *bool, def bool) bool {
	if v == nil {
		return def
	}
	return *v
}

func durationDefault(s string, def time.Duration) (time.Duration, error) {
	if s == "" {
		return def, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q in config: %w", s, err)
	}
	return d, nil
}

// loggingFlags registers the CLI-only diagnostics flags (--verbose,
// --log-format) on a command's FlagSet and initializes slog after parsing.
// These are intentionally not config-file keys.
type loggingFlags struct {
	verbose *bool
	format  *string
}

func addLoggingFlags(fs *flag.FlagSet) *loggingFlags {
	return &loggingFlags{
		verbose: fs.Bool("verbose", false, "enable info/debug progress logging to stderr"),
		format:  fs.String("log-format", "text", "log format: text or json"),
	}
}

func (l *loggingFlags) init() {
	logging.Init(*l.verbose, *l.format)
}

// cmdHelp renders versatile help: per-command text help, the config file
// reference, markdown (--llm for the comprehensive LLM-optimized document),
// or structured JSON.
func cmdHelp(args []string) int {
	fs := flag.NewFlagSet("help", flag.ExitOnError)
	format := fs.String("format", "text", "output format: text, markdown, or json")
	llm := fs.Bool("llm", false, "comprehensive LLM-optimized documentation (implies --format markdown)")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: dockervm help [command|config] [--format text|markdown|json] [--llm]\n\n")
		fs.PrintDefaults()
	}
	_ = parseInterspersed(fs, args)
	topic := ""
	if fs.NArg() > 0 {
		topic = fs.Arg(0)
	}
	formatValue := *format
	if *llm {
		formatValue = "markdown"
	}
	var err error
	switch formatValue {
	case "text":
		err = help.RenderText(os.Stdout, topic)
	case "markdown":
		err = help.RenderMarkdown(os.Stdout, topic, *llm)
	case "json":
		err = help.RenderJSON(os.Stdout, topic)
	default:
		fmt.Fprintf(os.Stderr, "help: invalid --format %q (want text, markdown, or json)\n", *format)
		return 2
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "help: %v\n", err)
		return 2
	}
	return 0
}

// parseInterspersed parses args allowing flags and positional arguments to
// be mixed (the standard flag package stops at the first positional).
// Flag arity is resolved via the FlagSet: bool flags take no value.
func parseInterspersed(fs *flag.FlagSet, args []string) error {
	var flags, positionals []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if idx := strings.Index(name, "="); idx >= 0 {
				continue // inline value: -flag=value
			}
			f := fs.Lookup(name)
			if f == nil {
				continue // unknown flag; Parse will report it
			}
			if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				continue
			}
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		positionals = append(positionals, a)
	}
	// The "--" separator keeps fs.Parse from treating positionals that start
	// with a dash as flags.
	parsed := append(flags, "--")
	parsed = append(parsed, positionals...)
	return fs.Parse(parsed)
}

func cmdBuild(args []string) int {
	cfg, configPath, err := loadConfigFor(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "build: %v\n", err)
		return 2
	}
	if configPath != "" {
		fmt.Fprintf(os.Stderr, "build: using config file %s (explicit flags override config values)\n", configPath)
	}
	b := cfg.Build

	fs := flag.NewFlagSet("build", flag.ExitOnError)
	logFlags := addLoggingFlags(fs)
	fs.String("config", "", "YAML config file (default: ./dockervm.yaml when present)")
	dockerfile := fs.String("f", b.Dockerfile, "Dockerfile to build (exactly one of -f/--image)")
	image := fs.String("image", b.Image, "existing image reference to convert")
	output := fs.String("o", b.Output, "output directory (required)")
	diskSize := fs.String("disk-size", strDefault(b.DiskSize, "2G"), "total virtual disk size, e.g. 512M, 2G, 10G")
	espSize := fs.String("esp-size", strDefault(b.ESPSize, "128M"), "EFI system partition size")
	formats := fs.String("format", strDefault(b.Format, "raw"), "output format: raw, qcow2, or both")
	tag := fs.String("tag", b.Tag, "tag for the image built from -f (default dockervm-build:latest)")
	contextDir := fs.String("context", b.Context, "docker build context (default: Dockerfile directory)")
	kernel := fs.String("kernel", b.Kernel, "kernel image path (default: autodetect /boot/vmlinuz-*)")
	initramfs := fs.String("initramfs", b.Initramfs, "optional initramfs image path")
	systemdBoot := fs.String("systemd-boot", b.SystemdBoot, "systemd-bootx64.efi path (default: autodetect)")
	initBinary := fs.String("init-binary", b.InitBinary, "dockervm-init binary path (default: next to this executable or PATH)")
	extraCmdline := fs.String("cmdline", b.Cmdline, "extra kernel command line parameters (space separated)")
	extraction := fs.String("extraction", strDefault(b.Extraction, "auto"), "rootfs extraction mode: auto, root, fakeroot, plain")
	network := fs.String("network", strDefault(b.Network.Mode, "dhcp"), "guest network mode: dhcp (LAN IP via DHCP), static, or none")
	staticIP := fs.String("ip", b.Network.IP, "static guest IP in CIDR form, e.g. 10.0.0.5/24 (with --network static)")
	gateway := fs.String("gateway", b.Network.Gateway, "static guest default gateway")
	dns := fs.String("dns", strings.Join(b.Network.DNS, ","), "static guest DNS servers, comma separated")
	hostname := fs.String("hostname", strDefault(b.Hostname, "dockervm"), "guest hostname")
	restart := fs.String("restart", strDefault(b.Restart.Policy, "on-failure"), "workload restart policy: always, on-failure, or no")
	maxRetries := fs.Int("restart-max-retries", intDefault(b.Restart.MaxRetries, 0), "maximum restart attempts; 0 = unlimited")
	backoffDefault, err := durationDefault(b.Restart.Backoff, time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "build: %v\n", err)
		return 2
	}
	backoff := fs.Duration("restart-backoff", backoffDefault, "base delay between restarts (doubles each attempt, capped at 30s)")
	busyboxPath := fs.String("busybox", b.Busybox, "static busybox binary to inject (default: autodetect); provides the guest shell and network tooling")
	opensslPath := fs.String("openssl", b.OpenSSL, "openssl binary for root password hashing (default: PATH lookup)")
	sshEnable := fs.Bool("ssh", boolDefault(b.SSH.Enabled, false), "enable the OpenSSH server in the guest (requires OpenSSH >= 10.0 on the build host for post-quantum KEX)")
	sshPort := fs.Int("ssh-port", intDefault(b.SSH.Port, 22), "SSH port")
	sshPasswordAuth := fs.Bool("ssh-password-auth", boolDefault(b.SSH.PasswordAuth, false), "allow password logins over SSH (default: public key only)")
	sshdPath := fs.String("sshd", b.SSH.SSHD, "sshd binary on the build host (default: autodetect)")
	sshdSessionPath := fs.String("sshd-session", b.SSH.SSHDSession, "sshd-session binary (default: autodetect near sshd and in common libexec paths)")
	sshKeygenPath := fs.String("ssh-keygen", b.SSH.SSHKeygen, "ssh-keygen binary for host key generation (default: autodetect)")
	rootPassword := fs.String("root-password", b.RootPassword, "root password (hashed into /etc/shadow; prefer --root-password-file to avoid shell history)")
	rootPasswordFile := fs.String("root-password-file", b.RootPasswordFile, "file containing the root password")
	sshKeys := stringListFlag(b.SSH.AuthorizedKeys)
	fs.Var(&sshKeys, "ssh-authorized-key", "root SSH authorized key (repeatable, combined with config keys); prefix with @ to read keys from a file, one per line")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: dockervm build (-f Dockerfile | --image REF) -o DIR [flags]\n\nConfig file: dockervm.yaml (section \"build\"); explicit flags override config values.\nSee \"dockervm help build\" and \"dockervm help config\".\n\n")
		fs.PrintDefaults()
	}
	_ = parseInterspersed(fs, args)
	logFlags.init()

	if *output == "" {
		fmt.Fprintln(os.Stderr, "build: -o output directory is required")
		return 2
	}
	if (*dockerfile == "") == (*image == "") {
		fmt.Fprintln(os.Stderr, "build: exactly one of -f Dockerfile or --image REF is required")
		return 2
	}
	diskBytes, err := size.Parse(*diskSize)
	if err != nil {
		fmt.Fprintf(os.Stderr, "build: --disk-size: %v\n", err)
		return 2
	}
	espBytes, err := size.Parse(*espSize)
	if err != nil {
		fmt.Fprintf(os.Stderr, "build: --esp-size: %v\n", err)
		return 2
	}
	var formatList []string
	switch *formats {
	case "raw":
		formatList = []string{"raw"}
	case "qcow2":
		formatList = []string{"qcow2"}
	case "both":
		formatList = []string{"raw", "qcow2"}
	default:
		fmt.Fprintf(os.Stderr, "build: invalid --format %q (want raw, qcow2, or both)\n", *formats)
		return 2
	}
	authorizedKeys, err := resolveKeys(sshKeys)
	if err != nil {
		fmt.Fprintf(os.Stderr, "build: %v\n", err)
		return 2
	}

	res, err := build.Run(context.Background(), build.Options{
		Dockerfile:        *dockerfile,
		ContextDir:        *contextDir,
		Image:             *image,
		Tag:               *tag,
		OutputDir:         *output,
		DiskSize:          diskBytes,
		ESPSize:           espBytes,
		Formats:           formatList,
		KernelPath:        *kernel,
		InitramfsPath:     *initramfs,
		SystemdBootPath:   *systemdBoot,
		InitBinaryPath:    *initBinary,
		ExtraCmdline:      strings.Fields(*extraCmdline),
		NetworkMode:       *network,
		StaticIP:          *staticIP,
		Gateway:           *gateway,
		DNS:               splitNonEmpty(*dns),
		Hostname:          *hostname,
		Restart:           *restart,
		MaxRetries:        *maxRetries,
		BackoffMs:         backoff.Milliseconds(),
		BusyboxPath:       *busyboxPath,
		SSH:               *sshEnable,
		SSHPort:           *sshPort,
		SSHPasswordAuth:   *sshPasswordAuth,
		SSHDPath:          *sshdPath,
		SSHDSessionPath:   *sshdSessionPath,
		SSHKeygenPath:     *sshKeygenPath,
		SSHAuthorizedKeys: authorizedKeys,
		RootPassword:      *rootPassword,
		RootPasswordFile:  *rootPasswordFile,
		OpenSSLPath:       *opensslPath,
		Extraction:        build.ExtractionMode(*extraction),
		Stdout:            os.Stdout,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "build: %v\n", err)
		return 1
	}
	fmt.Print(res.Summarize())
	fmt.Printf("  output:     %s\n", *output)
	return 0
}

// diskSpec picks the disk image and format from the manifest/output dir.
// In strict mode only the preferred format is considered and a missing file
// is an error (used by nomad, where the artifact URL must match the drive
// path exactly). Non-strict mode falls back to the other format (used by run
// and proxmox, where the local file is what gets used/copied).
func diskSpec(m *manifest.Manifest, dir string, prefer string, strict bool) (path, format string, err error) {
	order := []string{prefer}
	if !strict {
		if prefer == "raw" {
			order = append(order, "qcow2")
		} else {
			order = append(order, "raw")
		}
	}
	for _, f := range order {
		name, ok := m.Files[f]
		if !ok {
			continue
		}
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, f, nil
		}
	}
	if strict {
		name := m.Files[prefer]
		if name == "" {
			return "", "", fmt.Errorf("format %q requested but the manifest lists no %s image (files: %v); rebuild with --format both or pass a different --format", prefer, prefer, m.Files)
		}
		return "", "", fmt.Errorf("format %q requested but %q not found in %s; rebuild with --format both or pass a different --format", prefer, name, dir)
	}
	return "", "", fmt.Errorf("no usable disk image found in %s (manifest files: %v)", dir, m.Files)
}

func cmdRun(args []string) int {
	cfg, configPath, err := loadConfigFor(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "run: %v\n", err)
		return 2
	}
	if configPath != "" {
		fmt.Fprintf(os.Stderr, "run: using config file %s (explicit flags override config values)\n", configPath)
	}
	r := cfg.Run

	fs := flag.NewFlagSet("run", flag.ExitOnError)
	logFlags := addLoggingFlags(fs)
	fs.String("config", "", "YAML config file (default: ./dockervm.yaml when present)")
	memory := fs.Int("memory", intDefault(r.Memory, 512), "RAM in MiB")
	cpus := fs.Int("cpus", intDefault(r.CPUs, 1), "number of vCPUs")
	firmware := fs.String("firmware", r.Firmware, "OVMF firmware path; empty = direct kernel boot (fastest)")
	kvm := fs.Bool("kvm", boolDefault(r.KVM, true), "use KVM acceleration")
	net := fs.String("net", strDefault(r.Net, "bridge"), "network mode: bridge (real LAN IP via the host bridge) or none")
	bridge := fs.String("bridge", strDefault(r.Bridge, "virbr0"), "host bridge for --net bridge (requires qemu-bridge-helper permissions)")
	shell := fs.Bool("shell", boolDefault(r.Shell, false), "boot into an interactive busybox shell instead of the app (direct kernel boot only)")
	extra := fs.String("extra-args", r.ExtraArgs, "extra qemu arguments (space separated)")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: dockervm run DIR [flags]\n\nBridge networking attaches the VM to the host LAN; the guest configures its IP via DHCP (or the static address baked into the image). The host needs an existing bridge and qemu-bridge-helper permitted to add tap devices (e.g. setuid root, or run dockervm as root).\nConfig file: dockervm.yaml (section \"run\"). See \"dockervm help run\".\n\n")
		fs.PrintDefaults()
	}
	_ = parseInterspersed(fs, args)
	logFlags.init()
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	dir := fs.Arg(0)
	m, err := manifest.Load(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	diskPath, diskFormat, err := diskSpec(m, dir, "raw", false)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	useKVM := *kvm
	if useKVM {
		if _, err := os.Stat("/dev/kvm"); err != nil {
			fmt.Fprintln(os.Stderr, "run: /dev/kvm not available; falling back to TCG (slow)")
			useKVM = false
		}
	}

	if *net != "bridge" && *net != "none" {
		fmt.Fprintf(os.Stderr, "run: invalid --net %q (want bridge or none)\n", *net)
		return 2
	}

	qs := qemu.Spec{
		DiskImage:  diskPath,
		DiskFormat: diskFormat,
		MemoryMiB:  *memory,
		CPUs:       *cpus,
		KVM:        useKVM,
		Net:        qemu.NetSpec{Mode: *net, Bridge: *bridge},
		ExtraArgs:  strings.Fields(*extra),
	}
	if *firmware != "" {
		if *shell {
			fmt.Fprintln(os.Stderr, "run: --shell requires direct kernel boot; cannot be combined with --firmware")
			return 2
		}
		fw, err := boot.FindOVMF(*firmware)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		qs.Firmware = fw
	} else {
		kernel := filepath.Join(dir, "vmlinuz")
		if _, err := os.Stat(kernel); err != nil {
			fmt.Fprintf(os.Stderr, "run: kernel not found at %s; pass --firmware to boot via UEFI instead\n", kernel)
			return 1
		}
		qs.Kernel = kernel
		qs.Cmdline = m.KernelCmdline
		if *shell {
			if !m.BusyboxIncluded {
				fmt.Fprintln(os.Stderr, "run: image was built without busybox; rebuild with busybox available to use --shell")
				return 1
			}
			qs.Cmdline += " dockervm.shell=1"
		}
		if initrd := filepath.Join(dir, "initramfs.img"); fileExists(initrd) {
			qs.Initramfs = initrd
		}
	}

	cmdline, err := qs.CommandLine()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	qargs, err := qs.Args()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Fprintf(os.Stderr, "run: %s\n", cmdline)
	c := exec.Command(qs.BinaryName(), qargs...)
	c.Stdin = os.Stdin
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	if err := c.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "run: %v\n", err)
		return 1
	}
	return 0
}

func cmdNomad(args []string) int {
	cfg, configPath, err := loadConfigFor(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nomad: %v\n", err)
		return 2
	}
	if configPath != "" {
		fmt.Fprintf(os.Stderr, "nomad: using config file %s (explicit flags override config values)\n", configPath)
	}
	n := cfg.Nomad

	fs := flag.NewFlagSet("nomad", flag.ExitOnError)
	logFlags := addLoggingFlags(fs)
	fs.String("config", "", "YAML config file (default: ./dockervm.yaml when present)")
	artifactURL := fs.String("artifact-url", n.ArtifactURL, "HTTP(S) URL serving the disk image (required)")
	artifactChecksum := fs.String("artifact-checksum", n.ArtifactChecksum, "Nomad artifact checksum for the disk image, e.g. md5:... or sha256:...")
	format := fs.String("format", strDefault(n.Format, "raw"), "disk image format to reference: raw or qcow2")
	name := fs.String("name", n.Name, "job name (default: dockervm-<image>)")
	datacenters := fs.String("datacenters", strDefault(strings.Join(n.Datacenters, ","), "dc1"), "comma-separated datacenters")
	memory := fs.Int("memory", intDefault(n.Memory, 512), "RAM in MiB")
	cpus := fs.Int("cpus", intDefault(n.CPUs, 1), "number of vCPUs")
	kvm := fs.Bool("kvm", boolDefault(n.KVM, true), "use KVM acceleration on the client")
	kernelURL := fs.String("kernel-url", n.KernelURL, "URL of the kernel artifact; set for direct kernel boot instead of OVMF")
	initramfsURL := fs.String("initramfs-url", n.InitramfsURL, "URL of the initramfs artifact (with --kernel-url)")
	firmware := fs.String("firmware", strDefault(n.Firmware, "/usr/share/OVMF/OVMF_CODE.fd"), "OVMF path on the Nomad client (when not using --kernel-url)")
	net := fs.String("net", strDefault(n.Net, "bridge"), "network mode: bridge (real LAN IP on the client network) or none")
	bridge := fs.String("bridge", strDefault(n.Bridge, "virbr0"), "client bridge for --net bridge")
	vmIP := fs.String("vm-ip", n.VMIP, "static guest IP (CIDR) injected via kernel cmdline; requires --kernel-url")
	vmGW := fs.String("vm-gateway", n.VMGateway, "static guest gateway (with --vm-ip)")
	vmDNS := fs.String("vm-dns", n.VMDNS, "static guest DNS servers, comma separated (with --vm-ip)")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: dockervm nomad DIR --artifact-url URL [flags]\n\nPrints a Nomad job (raw_exec + QEMU) to stdout.\nConfig file: dockervm.yaml (section \"nomad\"). See \"dockervm help nomad\".\n\n")
		fs.PrintDefaults()
	}
	_ = parseInterspersed(fs, args)
	logFlags.init()
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	dir := fs.Arg(0)
	m, err := manifest.Load(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if *artifactURL == "" {
		fmt.Fprintln(os.Stderr, "nomad: --artifact-url is required")
		return 2
	}

	if *format != "raw" && *format != "qcow2" {
		fmt.Fprintf(os.Stderr, "nomad: invalid --format %q (want raw or qcow2)\n", *format)
		return 2
	}
	diskFile, diskFormat, err := diskSpec(m, dir, *format, true)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	jobName := *name
	if jobName == "" {
		jobName = "dockervm-" + sanitizeName(m.SourceImage)
	}

	if *net != "bridge" && *net != "none" {
		fmt.Fprintf(os.Stderr, "nomad: invalid --net %q (want bridge or none)\n", *net)
		return 2
	}
	var cmdlineExtra []string
	if *vmIP != "" {
		if *kernelURL == "" {
			fmt.Fprintln(os.Stderr, "nomad: --vm-ip requires --kernel-url (direct kernel boot); for UEFI boot, rebuild the image with --network static --ip ...")
			return 2
		}
		cmdlineExtra = append(cmdlineExtra, "dockervm.net=static", "dockervm.ip="+*vmIP)
		if *vmGW != "" {
			cmdlineExtra = append(cmdlineExtra, "dockervm.gw="+*vmGW)
		}
		if *vmDNS != "" {
			cmdlineExtra = append(cmdlineExtra, "dockervm.dns="+*vmDNS)
		}
	}

	hcl, err := nomad.JobHCL(nomad.Spec{
		JobName:          jobName,
		Datacenters:      strings.Split(*datacenters, ","),
		ArtifactURL:      *artifactURL,
		ArtifactChecksum: *artifactChecksum,
		DiskFileName:     filepath.Base(diskFile),
		DiskFormat:       diskFormat,
		KernelURL:        *kernelURL,
		InitramfsURL:     *initramfsURL,
		Cmdline:          m.KernelCmdline,
		CmdlineExtra:     cmdlineExtra,
		Firmware:         *firmware,
		Net:              qemu.NetSpec{Mode: *net, Bridge: *bridge},
		MemoryMiB:        *memory,
		CPUs:             *cpus,
		KVM:              *kvm,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Print(hcl)
	return 0
}

func cmdProxmox(args []string) int {
	cfg, configPath, err := loadConfigFor(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "proxmox: %v\n", err)
		return 2
	}
	if configPath != "" {
		fmt.Fprintf(os.Stderr, "proxmox: using config file %s (explicit flags override config values)\n", configPath)
	}
	p := cfg.Proxmox

	fs := flag.NewFlagSet("proxmox", flag.ExitOnError)
	logFlags := addLoggingFlags(fs)
	fs.String("config", "", "YAML config file (default: ./dockervm.yaml when present)")
	vmid := fs.Int("vmid", intDefault(p.VMID, 0), "Proxmox VM ID (required)")
	name := fs.String("name", p.Name, "VM name (default: dockervm-<image>)")
	storage := fs.String("storage", strDefault(p.Storage, "local-lvm"), "Proxmox storage for the imported disk")
	imagePath := fs.String("image-path", p.ImagePath, "image path on the Proxmox host (default: image file name)")
	memory := fs.Int("memory", intDefault(p.Memory, 512), "RAM in MiB")
	cpus := fs.Int("cpus", intDefault(p.CPUs, 1), "number of vCPUs")
	bridge := fs.String("bridge", strDefault(p.Bridge, "vmbr0"), "network bridge")
	start := fs.Bool("start", boolDefault(p.Start, true), "start the VM after import")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: dockervm proxmox DIR --vmid N [flags]\n\nPrints a Proxmox import script to stdout; review it, copy the image to the Proxmox host, then run it there.\nConfig file: dockervm.yaml (section \"proxmox\"). See \"dockervm help proxmox\".\n\n")
		fs.PrintDefaults()
	}
	_ = parseInterspersed(fs, args)
	logFlags.init()
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	dir := fs.Arg(0)
	m, err := manifest.Load(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if *vmid <= 0 {
		fmt.Fprintln(os.Stderr, "proxmox: --vmid is required")
		return 2
	}

	diskFile, _, err := diskSpec(m, dir, "qcow2", false)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	vmName := *name
	if vmName == "" {
		vmName = "dockervm-" + sanitizeName(m.SourceImage)
	}
	imgPath := *imagePath
	if imgPath == "" {
		imgPath = filepath.Base(diskFile)
	}

	script, err := proxmox.ImportScript(proxmox.Spec{
		VMID:      *vmid,
		Name:      vmName,
		Storage:   *storage,
		ImagePath: imgPath,
		MemoryMiB: *memory,
		CPUs:      *cpus,
		Bridge:    *bridge,
		Start:     *start,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Print(script)
	return 0
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

// splitNonEmpty splits a comma-separated flag value, dropping empty entries.
func splitNonEmpty(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// stringListFlag collects a repeatable string flag.
type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }

func (s *stringListFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// resolveKeys expands authorized-key flag values: entries prefixed with @
// are read from a file (one key per line), everything else is used as-is.
func resolveKeys(values []string) ([]string, error) {
	var out []string
	for _, v := range values {
		if strings.HasPrefix(v, "@") {
			path := strings.TrimPrefix(v, "@")
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("read authorized keys file %s: %w", path, err)
			}
			for _, line := range strings.Split(string(data), "\n") {
				if line = strings.TrimSpace(line); line != "" {
					out = append(out, line)
				}
			}
			continue
		}
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out, nil
}

// sanitizeName converts an image reference into a job/VM-name-safe string.
func sanitizeName(ref string) string {
	ref = strings.TrimPrefix(ref, "docker.io/library/")
	r := strings.NewReplacer(":", "-", "/", "-", "@", "-", ".", "-")
	name := r.Replace(ref)
	return strings.Trim(name, "-")
}

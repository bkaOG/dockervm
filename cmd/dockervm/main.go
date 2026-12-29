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
		usage()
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
  dockervm version

Run "dockervm <command> -h" for command-specific flags.
`, version)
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
	fs := flag.NewFlagSet("build", flag.ExitOnError)
	dockerfile := fs.String("f", "", "Dockerfile to build (exactly one of -f/--image)")
	image := fs.String("image", "", "existing image reference to convert")
	output := fs.String("o", "", "output directory (required)")
	diskSize := fs.String("disk-size", "2G", "total virtual disk size, e.g. 512M, 2G, 10G")
	espSize := fs.String("esp-size", "128M", "EFI system partition size")
	formats := fs.String("format", "raw", "output format: raw, qcow2, or both")
	tag := fs.String("tag", "", "tag for the image built from -f (default dockervm-build:latest)")
	contextDir := fs.String("context", "", "docker build context (default: Dockerfile directory)")
	kernel := fs.String("kernel", "", "kernel image path (default: autodetect /boot/vmlinuz-*)")
	initramfs := fs.String("initramfs", "", "optional initramfs image path")
	systemdBoot := fs.String("systemd-boot", "", "systemd-bootx64.efi path (default: autodetect)")
	initBinary := fs.String("init-binary", "", "dockervm-init binary path (default: next to this executable or PATH)")
	extraCmdline := fs.String("cmdline", "", "extra kernel command line parameters (space separated)")
	extraction := fs.String("extraction", "auto", "rootfs extraction mode: auto, root, fakeroot, plain")
	network := fs.String("network", "dhcp", "guest network mode: dhcp (LAN IP via DHCP), static, or none")
	staticIP := fs.String("ip", "", "static guest IP in CIDR form, e.g. 10.0.0.5/24 (with --network static)")
	gateway := fs.String("gateway", "", "static guest default gateway")
	dns := fs.String("dns", "", "static guest DNS servers, comma separated")
	hostname := fs.String("hostname", "dockervm", "guest hostname")
	restart := fs.String("restart", "on-failure", "workload restart policy: always, on-failure, or no")
	maxRetries := fs.Int("restart-max-retries", 0, "maximum restart attempts; 0 = unlimited")
	backoff := fs.Duration("restart-backoff", time.Second, "base delay between restarts (doubles each attempt, capped at 30s)")
	busyboxPath := fs.String("busybox", "", "static busybox binary to inject (default: autodetect); provides the guest shell and network tooling")
	sshEnable := fs.Bool("ssh", false, "enable the OpenSSH server in the guest (requires OpenSSH >= 10.0 on the build host for post-quantum KEX)")
	sshPort := fs.Int("ssh-port", 22, "SSH port")
	sshPasswordAuth := fs.Bool("ssh-password-auth", false, "allow password logins over SSH (default: public key only)")
	sshdPath := fs.String("sshd", "", "sshd binary on the build host (default: autodetect)")
	sshdSessionPath := fs.String("sshd-session", "", "sshd-session binary (default: autodetect near sshd and in common libexec paths)")
	sshKeygenPath := fs.String("ssh-keygen", "", "ssh-keygen binary for host key generation (default: autodetect)")
	rootPassword := fs.String("root-password", "", "root password (hashed into /etc/shadow; prefer --root-password-file to avoid shell history)")
	rootPasswordFile := fs.String("root-password-file", "", "file containing the root password")
	var sshKeys stringListFlag
	fs.Var(&sshKeys, "ssh-authorized-key", "root SSH authorized key (repeatable); prefix with @ to read keys from a file, one per line")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: dockervm build (-f Dockerfile | --image REF) -o DIR [flags]\n\n")
		fs.PrintDefaults()
	}
	_ = parseInterspersed(fs, args)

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
func diskSpec(m *manifest.Manifest, dir string, prefer string) (path, format string, err error) {
	order := []string{prefer}
	if prefer == "raw" {
		order = append(order, "qcow2")
	} else {
		order = append(order, "raw")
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
	return "", "", fmt.Errorf("no usable disk image found in %s (manifest files: %v)", dir, m.Files)
}

func cmdRun(args []string) int {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	memory := fs.Int("memory", 512, "RAM in MiB")
	cpus := fs.Int("cpus", 1, "number of vCPUs")
	firmware := fs.String("firmware", "", "OVMF firmware path; empty = direct kernel boot (fastest)")
	kvm := fs.Bool("kvm", true, "use KVM acceleration")
	net := fs.String("net", "bridge", "network mode: bridge (real LAN IP via the host bridge) or none")
	bridge := fs.String("bridge", "virbr0", "host bridge for --net bridge (requires qemu-bridge-helper permissions)")
	shell := fs.Bool("shell", false, "boot into an interactive busybox shell instead of the app (direct kernel boot only)")
	extra := fs.String("extra-args", "", "extra qemu arguments (space separated)")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: dockervm run DIR [flags]\n\nBridge networking attaches the VM to the host LAN; the guest configures its IP via DHCP (or the static address baked into the image). The host needs an existing bridge and qemu-bridge-helper permitted to add tap devices (e.g. setuid root, or run dockervm as root).\n\n")
		fs.PrintDefaults()
	}
	_ = parseInterspersed(fs, args)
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
	diskPath, diskFormat, err := diskSpec(m, dir, "raw")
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

	fmt.Fprintf(os.Stderr, "run: %s\n", qs.CommandLine())
	c := exec.Command(qs.BinaryName(), qs.Args()...)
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
	fs := flag.NewFlagSet("nomad", flag.ExitOnError)
	artifactURL := fs.String("artifact-url", "", "HTTP(S) URL serving the disk image (required)")
	format := fs.String("format", "raw", "disk image format to reference: raw or qcow2")
	name := fs.String("name", "", "job name (default: dockervm-<image>)")
	datacenters := fs.String("datacenters", "dc1", "comma-separated datacenters")
	memory := fs.Int("memory", 512, "RAM in MiB")
	cpus := fs.Int("cpus", 1, "number of vCPUs")
	kvm := fs.Bool("kvm", true, "use KVM acceleration on the client")
	kernelURL := fs.String("kernel-url", "", "URL of the kernel artifact; set for direct kernel boot instead of OVMF")
	initramfsURL := fs.String("initramfs-url", "", "URL of the initramfs artifact (with --kernel-url)")
	firmware := fs.String("firmware", "/usr/share/OVMF/OVMF_CODE.fd", "OVMF path on the Nomad client (when not using --kernel-url)")
	net := fs.String("net", "bridge", "network mode: bridge (real LAN IP on the client network) or none")
	bridge := fs.String("bridge", "virbr0", "client bridge for --net bridge")
	vmIP := fs.String("vm-ip", "", "static guest IP (CIDR) injected via kernel cmdline; requires --kernel-url")
	vmGW := fs.String("vm-gateway", "", "static guest gateway (with --vm-ip)")
	vmDNS := fs.String("vm-dns", "", "static guest DNS servers, comma separated (with --vm-ip)")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: dockervm nomad DIR --artifact-url URL [flags]\n\nPrints a Nomad job (raw_exec + QEMU) to stdout.\n\n")
		fs.PrintDefaults()
	}
	_ = parseInterspersed(fs, args)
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
	diskFile, diskFormat, err := diskSpec(m, dir, *format)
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
		JobName:      jobName,
		Datacenters:  strings.Split(*datacenters, ","),
		ArtifactURL:  *artifactURL,
		DiskFileName: filepath.Base(diskFile),
		DiskFormat:   diskFormat,
		KernelURL:    *kernelURL,
		InitramfsURL: *initramfsURL,
		Cmdline:      m.KernelCmdline,
		CmdlineExtra: cmdlineExtra,
		Firmware:     *firmware,
		Net:          qemu.NetSpec{Mode: *net, Bridge: *bridge},
		MemoryMiB:    *memory,
		CPUs:         *cpus,
		KVM:          *kvm,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Print(hcl)
	return 0
}

func cmdProxmox(args []string) int {
	fs := flag.NewFlagSet("proxmox", flag.ExitOnError)
	vmid := fs.Int("vmid", 0, "Proxmox VM ID (required)")
	name := fs.String("name", "", "VM name (default: dockervm-<image>)")
	storage := fs.String("storage", "local-lvm", "Proxmox storage for the imported disk")
	imagePath := fs.String("image-path", "", "image path on the Proxmox host (default: image file name)")
	memory := fs.Int("memory", 512, "RAM in MiB")
	cpus := fs.Int("cpus", 1, "number of vCPUs")
	bridge := fs.String("bridge", "vmbr0", "network bridge")
	start := fs.Bool("start", true, "start the VM after import")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: dockervm proxmox DIR --vmid N [flags]\n\nPrints a Proxmox import script to stdout; review it, copy the image to the Proxmox host, then run it there.\n\n")
		fs.PrintDefaults()
	}
	_ = parseInterspersed(fs, args)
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

	diskFile, _, err := diskSpec(m, dir, "qcow2")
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

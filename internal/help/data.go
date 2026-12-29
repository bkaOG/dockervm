package help

// Curated documentation data. Keep in sync with cmd/dockervm flag
// registrations and internal/config YAML tags; TestConfigFieldsDocumented
// guards the config side via reflection.

const overview = `dockervm converts any Dockerfile or Docker image into a tiny bootable VM
image (raw/qcow2) with a configurable disk size. The VM boots your image's
entrypoint/cmd under a static Go PID 1 (dockervm-init) with guest networking
(LAN bridge, DHCP or static IP), app restart supervision, a busybox shell,
and optional OpenSSH with post-quantum key exchange. Images run on local
QEMU/KVM, as Nomad jobs, and as Proxmox VMs.`

var conventions = []string{
	"Config files: every command accepts --config FILE (YAML). Without it, ./dockervm.yaml or ./dockervm.yml is used when present. Precedence: explicit CLI flags > config file > built-in defaults. Unknown config fields are rejected.",
	"Sizes accept binary units: 512M, 2G, 1.5G, 10GiB. Durations use Go syntax: 1s, 500ms, 2m.",
	"@file syntax: values prefixed with @ read content from a file (e.g. --ssh-authorized-key @keys.txt, one key per line).",
	"Kernel cmdline overrides inside the guest: dockervm.net=, dockervm.ip=, dockervm.gw=, dockervm.dns=, dockervm.hostname=, dockervm.shell=1, dockervm.ssh=0|1. They beat the baked-in image config.",
	"Networking is LAN bridge only: the VM attaches to a host bridge and gets a real LAN IP (guest DHCP or static). No NAT/port-forwarding. The host needs an existing bridge and qemu-bridge-helper permission.",
	"dockervm-init must sit next to the dockervm binary (or in PATH); it is injected into every image as PID 1.",
	"Root passwords are hashed on the build host (openssl SHA-512 crypt) and only the hash is stored; prefer --root-password-file / rootPasswordFile over CLI/config plaintext.",
	"SSH requires OpenSSH >= 10.0 on the build host for post-quantum key exchange (mlkem768x25519-sha256). PQ covers key exchange only; signatures remain classical.",
}

var loggingFlagDocs = []FlagDoc{
	{"verbose", "bool", "false", "Enable info/debug progress logging to stderr (CLI-only)", ""},
	{"log-format", "string", "text", "Log format: text or json (CLI-only)", ""},
}

var commands = []CommandDoc{
	{
		Name:  "build",
		Usage: "dockervm build (-f Dockerfile | --image REF) -o DIR [flags]",
		Short: "Build a bootable VM image (raw/qcow2) from a Dockerfile or existing image.",
		Long: `The pipeline: docker build/pull, docker export + inspect, rootfs extraction
(root/fakeroot/plain), injection of dockervm-init + /dockervm/config.json +
busybox (+ OpenSSH when enabled), then rootless image construction: GPT via
sfdisk, ext4 root via mkfs.ext4 -d -E offset, FAT32 ESP via mkfs.vfat
--offset + mtools, systemd-boot at the UEFI fallback path, optional qcow2
conversion. Outputs land in DIR with a build-manifest.json.`,
		Flags: []FlagDoc{
			{"config", "string", "", "YAML config file (default: ./dockervm.yaml when present)", ""},
			{"f", "string", "", "Dockerfile to build (exactly one of -f/--image)", "build.dockerfile"},
			{"image", "string", "", "Existing image reference to convert", "build.image"},
			{"o", "string", "", "Output directory (required)", "build.output"},
			{"disk-size", "size", "2G", "Total virtual disk size", "build.diskSize"},
			{"esp-size", "size", "128M", "EFI system partition size", "build.espSize"},
			{"format", "string", "raw", "Output format: raw, qcow2, or both", "build.format"},
			{"tag", "string", "", "Tag for the image built from -f", "build.tag"},
			{"context", "string", "", "Docker build context (default: Dockerfile directory)", "build.context"},
			{"kernel", "string", "", "Kernel image path (default: autodetect)", "build.kernel"},
			{"initramfs", "string", "", "Optional initramfs image path", "build.initramfs"},
			{"systemd-boot", "string", "", "systemd-bootx64.efi path (default: autodetect)", "build.systemdBoot"},
			{"init-binary", "string", "", "dockervm-init binary path (default: next to executable or PATH)", "build.initBinary"},
			{"cmdline", "string", "", "Extra kernel command line parameters (space separated)", "build.cmdline"},
			{"extraction", "string", "auto", "Rootfs extraction mode: auto, root, fakeroot, plain", "build.extraction"},
			{"hostname", "string", "dockervm", "Guest hostname", "build.hostname"},
			{"network", "string", "dhcp", "Guest network mode: dhcp, static, or none", "build.network.mode"},
			{"ip", "string", "", "Static guest IP in CIDR form (with --network static)", "build.network.ip"},
			{"gateway", "string", "", "Static guest default gateway", "build.network.gateway"},
			{"dns", "list", "", "Static guest DNS servers, comma separated", "build.network.dns"},
			{"restart", "string", "on-failure", "Restart policy: always, on-failure, or no", "build.restart.policy"},
			{"restart-max-retries", "int", "0", "Maximum restart attempts; 0 = unlimited", "build.restart.maxRetries"},
			{"restart-backoff", "duration", "1s", "Base restart delay (doubles per attempt, capped at 30s)", "build.restart.backoff"},
			{"busybox", "string", "", "Static busybox binary to inject (default: autodetect)", "build.busybox"},
			{"openssl", "string", "", "openssl binary for password hashing (default: PATH lookup)", "build.openssl"},
			{"ssh", "bool", "false", "Enable OpenSSH in the guest (needs OpenSSH >= 10.0 for PQ KEX)", "build.ssh.enabled"},
			{"ssh-port", "int", "22", "SSH port", "build.ssh.port"},
			{"ssh-password-auth", "bool", "false", "Allow password logins over SSH (default: keys only)", "build.ssh.passwordAuth"},
			{"ssh-authorized-key", "list", "", "Root authorized key (repeatable, combined with config; @file supported)", "build.ssh.authorizedKeys"},
			{"sshd", "string", "", "sshd binary on the build host (default: autodetect)", "build.ssh.sshd"},
			{"sshd-session", "string", "", "sshd-session binary (default: autodetect)", "build.ssh.sshdSession"},
			{"ssh-keygen", "string", "", "ssh-keygen binary for host keys (default: autodetect)", "build.ssh.sshKeygen"},
			{"root-password", "string", "", "Root password (hashed into /etc/shadow; prefer the file variant)", "build.rootPassword"},
			{"root-password-file", "string", "", "File containing the root password", "build.rootPasswordFile"},
		},
		Examples: []string{
			"dockervm build -f Dockerfile -o out/myapp --disk-size 2G --format both",
			"dockervm build --image nginx:alpine -o out/nginx --disk-size 512M",
			"dockervm build --image myapp -o out/myapp --network static --ip 10.0.0.5/24 --gateway 10.0.0.1",
			"dockervm build --image myapp -o out/myapp --ssh --ssh-authorized-key @keys.txt --root-password-file ./rootpw.txt",
			"dockervm build --config dockervm.yaml   # all options from the config file",
		},
	},
	{
		Name:  "run",
		Usage: "dockervm run DIR [flags]",
		Short: "Boot a built image locally on QEMU/KVM with LAN bridge networking.",
		Long: `Boots via direct kernel boot by default (fast, no firmware needed) or via
OVMF with --firmware. Networking attaches the VM to a host bridge; the guest
configures its LAN IP via DHCP or the static address baked into the image.
The host needs an existing bridge and qemu-bridge-helper permission.`,
		Flags: []FlagDoc{
			{"config", "string", "", "YAML config file (default: ./dockervm.yaml when present)", ""},
			{"memory", "int", "512", "RAM in MiB", "run.memory"},
			{"cpus", "int", "1", "Number of vCPUs", "run.cpus"},
			{"firmware", "string", "", "OVMF firmware path; empty = direct kernel boot", "run.firmware"},
			{"kvm", "bool", "true", "Use KVM acceleration (falls back to TCG when /dev/kvm is missing)", "run.kvm"},
			{"net", "string", "bridge", "Network mode: bridge or none", "run.net"},
			{"bridge", "string", "virbr0", "Host bridge for --net bridge", "run.bridge"},
			{"shell", "bool", "false", "Boot into an interactive busybox shell instead of the app", "run.shell"},
			{"extra-args", "string", "", "Extra QEMU arguments (space separated)", "run.extraArgs"},
		},
		Examples: []string{
			"dockervm run out/myapp",
			"dockervm run out/myapp --bridge br0 --memory 1024 --cpus 2",
			"dockervm run out/myapp --shell   # interactive busybox shell inside the VM",
		},
	},
	{
		Name:  "nomad",
		Usage: "dockervm nomad DIR --artifact-url URL [flags]",
		Short: "Print a Nomad job (raw_exec + QEMU) that runs the VM.",
		Long: `Generates a job using Nomad's built-in raw_exec driver (requires
driver.raw_exec.enabled = true on clients). The job downloads the image via
artifact stanzas and execs QEMU with bridge networking. Static per-deployment
IPs are injected as kernel cmdline overrides (--vm-ip, requires --kernel-url
for direct kernel boot). Service discovery uses the VM's LAN IP directly.`,
		Flags: []FlagDoc{
			{"config", "string", "", "YAML config file (default: ./dockervm.yaml when present)", ""},
			{"artifact-url", "string", "", "HTTP(S) URL serving the disk image (required)", "nomad.artifactURL"},
			{"artifact-checksum", "string", "", "Nomad artifact checksum for the disk image, e.g. md5:... or sha256:...", "nomad.artifactChecksum"},
			{"format", "string", "raw", "Disk image format to reference: raw or qcow2", "nomad.format"},
			{"name", "string", "", "Job name (default: dockervm-<image>)", "nomad.name"},
			{"datacenters", "list", "dc1", "Comma-separated datacenters", "nomad.datacenters"},
			{"memory", "int", "512", "RAM in MiB", "nomad.memory"},
			{"cpus", "int", "1", "Number of vCPUs", "nomad.cpus"},
			{"kvm", "bool", "true", "Use KVM acceleration on the client", "nomad.kvm"},
			{"kernel-url", "string", "", "Kernel artifact URL; enables direct kernel boot", "nomad.kernelURL"},
			{"initramfs-url", "string", "", "Initramfs artifact URL (with --kernel-url)", "nomad.initramfsURL"},
			{"firmware", "string", "/usr/share/OVMF/OVMF_CODE.fd", "OVMF path on the client (when not using --kernel-url)", "nomad.firmware"},
			{"net", "string", "bridge", "Network mode: bridge or none", "nomad.net"},
			{"bridge", "string", "virbr0", "Client bridge for --net bridge", "nomad.bridge"},
			{"vm-ip", "string", "", "Static guest IP (CIDR) via cmdline; requires --kernel-url", "nomad.vmIP"},
			{"vm-gateway", "string", "", "Static guest gateway (with --vm-ip)", "nomad.vmGateway"},
			{"vm-dns", "string", "", "Static guest DNS servers (with --vm-ip)", "nomad.vmDNS"},
		},
		Examples: []string{
			"dockervm nomad out/myapp --artifact-url https://example.com/myapp/disk.img > myapp.nomad.hcl",
			"dockervm nomad out/myapp --artifact-url https://x/disk.img --kernel-url https://x/vmlinuz --vm-ip 10.0.0.5/24 --vm-gateway 10.0.0.1",
		},
	},
	{
		Name:  "proxmox",
		Usage: "dockervm proxmox DIR --vmid N [flags]",
		Short: "Print a Proxmox VE import script (qm create + qm importdisk).",
		Long: `Generates an idempotent bash script: qm create (q35, OVMF,
virtio-scsi-single, serial console) -> qm importdisk -> attach scsi0 ->
efidisk -> optional qm start. Review it, copy the image to the Proxmox host,
then run it there. The VM attaches to a bridge and configures its LAN IP via
DHCP or the static address baked into the image.`,
		Flags: []FlagDoc{
			{"config", "string", "", "YAML config file (default: ./dockervm.yaml when present)", ""},
			{"vmid", "int", "0", "Proxmox VM ID (required)", "proxmox.vmid"},
			{"name", "string", "", "VM name (default: dockervm-<image>)", "proxmox.name"},
			{"storage", "string", "local-lvm", "Proxmox storage for the imported disk", "proxmox.storage"},
			{"image-path", "string", "", "Image path on the Proxmox host (default: image file name)", "proxmox.imagePath"},
			{"memory", "int", "512", "RAM in MiB", "proxmox.memory"},
			{"cpus", "int", "1", "Number of vCPUs", "proxmox.cpus"},
			{"bridge", "string", "vmbr0", "Network bridge", "proxmox.bridge"},
			{"start", "bool", "true", "Start the VM after import", "proxmox.start"},
		},
		Examples: []string{
			"dockervm proxmox out/myapp --vmid 100 --storage local-lvm > import-proxmox.sh",
		},
	},
	{
		Name:  "help",
		Usage: "dockervm help [command|config] [--format text|markdown|json] [--llm]",
		Short: "Versatile help: per-command text, config reference, LLM-optimized markdown, or JSON.",
		Long: `Topics: a command name (build, run, nomad, proxmox, help, version) or
"config" for the YAML reference. --llm renders the comprehensive single
document optimized for LLM/agents. --format json emits structured data.`,
		Flags: []FlagDoc{
			{"format", "string", "text", "Output format: text, markdown, or json", ""},
			{"llm", "bool", "false", "Comprehensive LLM-optimized documentation (implies markdown)", ""},
		},
		Examples: []string{
			"dockervm help build",
			"dockervm help config",
			"dockervm help --llm > dockervm-llm.md",
			"dockervm help --format json | jq '.commands[].name'",
		},
	},
	{
		Name:     "version",
		Usage:    "dockervm version",
		Short:    "Print the dockervm version.",
		Examples: []string{"dockervm version"},
	},
}

var configFields = []FieldDoc{
	{"build.image", "string", "Existing image reference (exactly one of image/dockerfile)"},
	{"build.dockerfile", "string", "Dockerfile to build"},
	{"build.context", "string", "Docker build context (default: Dockerfile directory)"},
	{"build.tag", "string", "Tag for the built image"},
	{"build.output", "string", "Output directory"},
	{"build.diskSize", "size", "Total virtual disk size, e.g. 2G"},
	{"build.espSize", "size", "EFI system partition size, e.g. 128M"},
	{"build.format", "string", "raw, qcow2, or both"},
	{"build.kernel", "string", "Kernel path (autodetect when empty)"},
	{"build.initramfs", "string", "Optional initramfs path"},
	{"build.systemdBoot", "string", "systemd-bootx64.efi path (autodetect when empty)"},
	{"build.initBinary", "string", "dockervm-init binary path"},
	{"build.cmdline", "string", "Extra kernel parameters, space separated"},
	{"build.extraction", "string", "auto, root, fakeroot, or plain"},
	{"build.hostname", "string", "Guest hostname"},
	{"build.busybox", "string", "Static busybox path (autodetect when empty)"},
	{"build.openssl", "string", "openssl path for password hashing"},
	{"build.network.mode", "string", "dhcp, static, or none"},
	{"build.network.ip", "string", "Static IP in CIDR form"},
	{"build.network.gateway", "string", "Static default gateway"},
	{"build.network.dns", "list", "Static DNS servers"},
	{"build.restart.policy", "string", "always, on-failure, or no"},
	{"build.restart.maxRetries", "int", "Restart cap; 0 = unlimited"},
	{"build.restart.backoff", "duration", "Base restart delay, e.g. 1s"},
	{"build.ssh.enabled", "bool", "Enable OpenSSH in the guest"},
	{"build.ssh.port", "int", "SSH port"},
	{"build.ssh.passwordAuth", "bool", "Allow password logins over SSH"},
	{"build.ssh.authorizedKeys", "list", "Root authorized keys (@file supported)"},
	{"build.ssh.sshd", "string", "sshd path on the build host"},
	{"build.ssh.sshdSession", "string", "sshd-session path"},
	{"build.ssh.sshKeygen", "string", "ssh-keygen path"},
	{"build.rootPassword", "string", "Root password (prefer rootPasswordFile)"},
	{"build.rootPasswordFile", "string", "File containing the root password"},
	{"run.memory", "int", "RAM in MiB"},
	{"run.cpus", "int", "Number of vCPUs"},
	{"run.firmware", "string", "OVMF path; empty = direct kernel boot"},
	{"run.kvm", "bool", "Use KVM acceleration"},
	{"run.net", "string", "bridge or none"},
	{"run.bridge", "string", "Host bridge name"},
	{"run.shell", "bool", "Boot into a busybox shell"},
	{"run.extraArgs", "string", "Extra QEMU arguments"},
	{"nomad.artifactURL", "string", "URL serving the disk image"},
	{"nomad.artifactChecksum", "string", "Nomad artifact checksum, e.g. md5:... or sha256:..."},
	{"nomad.name", "string", "Job name"},
	{"nomad.datacenters", "list", "Nomad datacenters"},
	{"nomad.memory", "int", "RAM in MiB"},
	{"nomad.cpus", "int", "Number of vCPUs"},
	{"nomad.kvm", "bool", "Use KVM on the client"},
	{"nomad.kernelURL", "string", "Kernel artifact URL (direct kernel boot)"},
	{"nomad.initramfsURL", "string", "Initramfs artifact URL"},
	{"nomad.firmware", "string", "OVMF path on the client"},
	{"nomad.net", "string", "bridge or none"},
	{"nomad.bridge", "string", "Client bridge name"},
	{"nomad.vmIP", "string", "Static guest IP (requires kernelURL)"},
	{"nomad.vmGateway", "string", "Static guest gateway"},
	{"nomad.vmDNS", "string", "Static guest DNS servers, comma separated"},
	{"nomad.format", "string", "raw or qcow2"},
	{"proxmox.vmid", "int", "Proxmox VM ID"},
	{"proxmox.name", "string", "VM name"},
	{"proxmox.storage", "string", "Proxmox storage"},
	{"proxmox.imagePath", "string", "Image path on the Proxmox host"},
	{"proxmox.memory", "int", "RAM in MiB"},
	{"proxmox.cpus", "int", "Number of vCPUs"},
	{"proxmox.bridge", "string", "Network bridge"},
	{"proxmox.start", "bool", "Start the VM after import"},
}

const configExample = `# dockervm.yaml — every section optional; CLI flags override these values.
build:
  image: nginx:alpine          # or dockerfile: ./Dockerfile
  output: out/nginx
  diskSize: 2G
  espSize: 128M
  format: both                 # raw | qcow2 | both
  hostname: dockervm
  network:
    mode: dhcp                 # dhcp | static | none
    # ip: 10.0.0.5/24          # static mode
    # gateway: 10.0.0.1
    # dns: [1.1.1.1, 8.8.8.8]
  restart:
    policy: on-failure         # always | on-failure | no
    maxRetries: 0              # 0 = unlimited
    backoff: 1s
  ssh:
    enabled: true              # needs OpenSSH >= 10.0 on the build host
    port: 22
    passwordAuth: false
    authorizedKeys:
      - "ssh-ed25519 AAAA... you@laptop"
      - "@./team-keys.txt"
  rootPasswordFile: ./rootpw.txt

run:
  memory: 512
  cpus: 1
  net: bridge
  bridge: virbr0

nomad:
  artifactURL: https://example.com/images/nginx/disk.img
  kernelURL: https://example.com/images/nginx/vmlinuz
  bridge: br0
  # vmIP: 10.0.0.5/24          # requires kernelURL
  # vmGateway: 10.0.0.1

proxmox:
  vmid: 100
  storage: local-lvm
  bridge: vmbr0
  start: true
`

var exitCodes = []ExitCodeDoc{
	{0, "Success"},
	{1, "Runtime failure (build error, missing tool, manifest problem, QEMU exit code propagated by run)"},
	{2, "Usage error (invalid flags, missing required arguments, invalid config file, unknown help topic)"},
}

// init appends the CLI-only diagnostics flags to the commands that accept
// them, keeping the flag lists in one place.
func init() {
	for i := range commands {
		switch commands[i].Name {
		case "build", "run", "nomad", "proxmox":
			commands[i].Flags = append(commands[i].Flags, loggingFlagDocs...)
		}
	}
}

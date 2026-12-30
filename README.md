# dockervm

[![CI](https://github.com/bkaOG/dockervm/actions/workflows/ci.yml/badge.svg)](https://github.com/bkaOG/dockervm/actions/workflows/ci.yml)

Turn any Dockerfile (or existing Docker image) into a tiny, bootable VM image with a
configurable disk size — runnable on local KVM/QEMU and in Nomad.

## Vision

Containers and VMs are usually an either/or choice. `dockervm` gives you both: keep the
Docker workflow you already have (Dockerfiles, images, registries) and get a real
hardware-virtualized machine out of it:

- **Strong isolation** — every workload gets its own kernel, unlike shared-kernel containers.
- **Tiny** — no distribution userland is added; the VM contains exactly your image's
  root filesystem plus a small static init. Boot in well under a second with direct
  kernel boot.
- **Configurable disk size** — pick the virtual disk size at build time (e.g. `512M`,
  `2G`, `10G`); the root filesystem is created to match.
- **Portable artifacts** — plain `raw`/`qcow2` disk images plus a kernel. Run them on
  local QEMU/KVM or schedule them with Nomad. The qcow2 format also imports into other
  hypervisors manually (e.g. Proxmox `qm importdisk`).

## How it works (summary)

```
Dockerfile / image
      │  docker build|pull, docker export, docker inspect
      ▼
root filesystem + image config (entrypoint, cmd, env)
      │  inject static "dockervm-init" (PID 1) + /dockervm/config.json
      ▼
bootable disk image (GPT):
      ├── ESP (FAT32): systemd-boot + kernel (+ optional initramfs)
      └── root (ext4): your image's rootfs, sized via --disk-size
      │
      ├── raw  ──► local QEMU/KVM, Nomad (raw_exec + qemu)
      └── qcow2 ─► Nomad, other hypervisors (manual import)
```

See [docs/design.md](docs/design.md) for the full architecture, disk layout, and the
exact host tooling used at each stage.

## Quickstart

```sh
make build   # produces bin/dockervm and bin/dockervm-init

# Build a VM image from a Dockerfile, 2G virtual disk, raw + qcow2 output.
# The guest gets a LAN IP via DHCP, restarts the app on crash, and includes
# a busybox shell (requires a static busybox on the build host).
bin/dockervm build -f Dockerfile -o out/myapp --disk-size 2G --format both

# Or from an existing image, with a static IP and a restart cap
bin/dockervm build --image nginx:alpine -o out/nginx --disk-size 512M \
  --network static --ip 10.0.0.5/24 --gateway 10.0.0.1 --dns 1.1.1.1 \
  --restart on-failure --restart-max-retries 10

# Boot it locally on KVM, attached to your LAN bridge (real LAN IP).
# The host needs an existing bridge and qemu-bridge-helper permitted to
# add tap devices (setuid root, or run as root).
bin/dockervm run out/nginx --bridge virbr0

# Boot into an interactive busybox shell inside the VM instead of the app
bin/dockervm run out/nginx --shell

# Generate a Nomad job that runs the VM on a client bridge; optionally pin
# a static IP via kernel cmdline overrides (requires --kernel-url).
# qcow2 works too: --format qcow2 (QEMU reads it natively on the client).
# Default boot is the all-in-one image via OVMF — only the disk artifact is
# needed; --kernel-url opts into direct kernel boot with extra artifacts.
bin/dockervm nomad out/nginx --artifact-url https://example.com/images/nginx/disk.img \
  --kernel-url https://example.com/images/nginx/vmlinuz \
  --bridge br0 --vm-ip 10.0.0.5/24 --vm-gateway 10.0.0.1 > nginx.nomad.hcl
```

### Architectures: x86-64 and aarch64

Images can target **x86_64** (default on x86-64 hosts) or **aarch64**
(default on ARM64 hosts); select explicitly with `--arch x86_64|aarch64`
(or `build.arch` in the YAML config). The target arch selects the ESP
bootloader path (`BOOTX64.EFI` vs `BOOTAA64.EFI`), the systemd-boot and
OVMF/AAVMF firmware candidates, the kernel console (`ttyS0` vs `ttyAMA0`),
and the QEMU binary/machine (`qemu-system-x86_64`/q35 vs
`qemu-system-aarch64`/virt). `run` and `nomad` read the arch from the
image's manifest, so an aarch64 image boots with the right QEMU
automatically (on x86-64 hosts via TCG emulation).

Guest binaries must match the target arch — the build verifies this and
fails loudly on mismatch: pass `--init-binary`/`--busybox` pointing at
an aarch64 `dockervm-init`/busybox when cross-building (the dist tarballs
ship both arches), and note that SSH injection requires a target-arch
`sshd` (build on an ARM host for aarch64 images with `--ssh`). For
aarch64 direct kernel boot, QEMU expects an uncompressed `Image`.

### Guest runtime behavior

- **Networking (LAN bridge only)**: the VM's virtio NIC is attached to a host
  bridge (`-netdev bridge,br=...`), so the guest is a first-class citizen on
  the LAN. At boot, `dockervm-init` brings up the NIC and configures it with
  busybox: DHCP via `udhcpc` (default) or a static address
  (`--network static --ip ... --gateway ... --dns ...`). Kernel cmdline
  overrides (`dockervm.net=`, `dockervm.ip=`, `dockervm.gw=`, `dockervm.dns=`,
  `dockervm.hostname=`) win over the baked-in config, which is how the Nomad
  generator pins per-deployment IPs. `--network none` disables networking (and
  makes busybox optional).
- **Restart on crash**: `dockervm-init` supervises the app. Default policy
  `on-failure` restarts it with exponential backoff (1s base, doubled, capped
  at 30s); `always` and `no` are also supported, with an optional
  `--restart-max-retries` cap. A shutdown signal (SIGTERM/SIGINT) stops the
  restart loop and powers the VM off. When the workload finally exits, the VM
  powers off.
- **busybox shell**: a static busybox is injected at `/bin/busybox` with
  applet symlinks (`sh`, `ip`, `udhcpc`, `ps`, `vi`, `ping`, ...).
  `dockervm run --shell` boots into an interactive shell with a controlling
  TTY instead of starting the app — useful for inspecting the image or
  debugging boot issues.
- **Exposed ports**: `EXPOSE` declarations are captured from the image config
  into the manifest for reference; with bridge networking the app is simply
  reachable at `<vm-ip>:<port>` — no port publishing needed.

### SSH access

`--ssh` injects an **OpenSSH ≥ 9.0** server with **post-quantum hybrid key
exchange** preferred in the generated `sshd_config` (version-aware):
`sntrup761x25519-sha512` (PQ since 9.0) and `mlkem768x25519-sha256`
(ML-KEM-768 + X25519, added in 9.9, default since 10.0) — mlkem is only
listed when the host sshd supports it, because sshd rejects unknown
algorithms. Dropbear was evaluated and rejected: it has no post-quantum
support. Note that PQ here covers key exchange only — authentication
signatures remain classical. The build copies `sshd` (plus `sshd-session`
on ≥ 10.0) and their shared-library closure into the image, generates host
keys, and `dockervm-init` runs sshd as a supervised background service
(with exponential backoff on crash). **Host keys are generated at build
time, so every VM started from the same image shares them** — the build
emits a warning; treat the image as sensitive and prefer per-boot keys
once implemented. The build also warns when SSH is enabled without any
login method (no keys, no password).

```sh
# Key-based root login (default: password auth disabled)
bin/dockervm build --image myapp -o out/myapp --ssh \
  --ssh-authorized-key "ssh-ed25519 AAAA... you@laptop" \
  --ssh-authorized-key @./team-keys.txt

# ...or password login (hash only is stored, via openssl SHA-512 crypt)
bin/dockervm build --image myapp -o out/myapp --ssh \
  --root-password-file ./rootpw.txt --ssh-password-auth

ssh root@<vm-ip>    # VM is on the LAN via bridge networking
```

See [docs/design.md](docs/design.md#ssh-access-openssh-with-post-quantum-key-exchange)
for the full design, including what PQ does and does not protect.

### YAML config files

Every command accepts `--config FILE`; without it, `./dockervm.yaml` or
`./dockervm.yml` is used when present. **Precedence: explicit CLI flags >
config file > built-in defaults.** Unknown fields are rejected (strict
parsing), so typos fail loudly. All command switches have config equivalents:

```yaml
# dockervm.yaml
build:
  image: nginx:alpine
  output: out/nginx
  diskSize: 2G
  format: both
  network: { mode: dhcp }
  restart: { policy: on-failure, maxRetries: 0, backoff: 1s }
  ssh:
    enabled: true
    authorizedKeys: ["ssh-ed25519 AAAA... you@laptop", "@./team-keys.txt"]
  rootPasswordFile: ./rootpw.txt
run:    { memory: 512, bridge: virbr0 }
nomad:  { artifactURL: https://example.com/nginx/disk.img, bridge: br0 }
```

```sh
dockervm build                      # everything from dockervm.yaml
dockervm build --disk-size 4G       # flag overrides the config value
dockervm build --config other.yaml  # explicit config file
```

### Help

```sh
dockervm help              # overview + conventions
dockervm help build        # per-command help: flags, config keys, examples
dockervm help config       # full YAML config field reference
dockervm help --llm        # comprehensive LLM-optimized markdown document
dockervm help --format json | jq .   # structured documentation for tooling
```

### Logging & progress output

Diagnostics go to stderr; product output (generated jobs/scripts, summaries)
stays on stdout. Builds print human-oriented step lines to stderr by default
(`==> exporting root filesystem`, …, `build finished in 3.2s`) so long
builds never look hung; `--quiet` suppresses them. Diagnostics use
structured `log/slog`: quiet by default (warnings only), `--verbose`
enables info/debug logs (including every external command executed), and
`--log-format json` emits structured JSON for CI aggregation (invalid
formats are rejected). Inside the VM, `dockervm-init` logs to the serial
console with an uptime prefix (`dockervm-init [+12.3s] ...`). Builds are
cancelable: Ctrl-C/SIGTERM kills in-flight child processes (docker,
mkfs, qemu-img) instead of orphaning them.

### How the build works rootlessly

The rootfs is exported with `docker export` and unpacked with `tar`. To
preserve file ownership without root, install **fakeroot**: extraction then
runs under `fakeroot -s <state>` and the subsequent `mkfs.ext4 -d` replays the
recorded ownership via `fakeroot -i <state>`. Without fakeroot (or root), the
build still works but all files end up owned by the build user — the manifest
records this as a warning. Use `--extraction root|fakeroot|plain|auto` to
control the mode explicitly.

## Host requirements

The build host needs (mostly standard virtualization tooling):

| Tool | Purpose |
|---|---|
| Go ≥ 1.27 | build `dockervm` and `dockervm-init` |
| gopkg.in/yaml.v3 | the only Go module dependency (YAML config files); fetched by `go build` |
| Docker (or podman) | build/pull images, export rootfs |
| tar + fakeroot | rootfs extraction with ownership preserved (rootless) |
| busybox-static | guest shell + network configuration inside the VM; must match the target arch (`--busybox` when cross-building). Note: injected applets **replace same-named binaries of the application image** (e.g. its `/bin/sh`) with busybox symlinks |
| OpenSSH ≥ 9.0 (`sshd`, `ssh-keygen`; `sshd-session` on ≥ 10.0) | guest SSH server with post-quantum key exchange (`--ssh`); ML-KEM needs ≥ 9.9, older versions are rejected; sshd must match the target arch |
| openssl | root password hashing (`--root-password[-file]`) |
| util-linux (`sfdisk`) | GPT partitioning of the image file |
| e2fsprogs (`mkfs.ext4`) | root filesystem, populated without root via `-d` |
| dosfstools (`mkfs.vfat`) | EFI system partition |
| mtools (`mcopy`, `mmd`) | copy boot files into the ESP without mounting |
| qemu-img | raw → qcow2 conversion |
| QEMU + KVM, OVMF/AAVMF | local test runs (`dockervm run`); `qemu-system-x86_64` + OVMF on x86-64, `qemu-system-aarch64` + AAVMF/OVMF on aarch64 |
| systemd-boot (`systemd-bootx64.efi` / `systemd-bootaa64.efi`) | UEFI bootloader placed on the ESP (arch-dependent) |
| a kernel with virtio + ext4 built in | e.g. distro cloud/KVM kernels; or supply an initramfs; aarch64 direct boot wants an uncompressed `Image` |

All image construction happens on a plain file — **no root, no loop devices, no
mounts required** on the build host.

## CI & standalone binaries

`make dist` cross-compiles static, stripped binaries for **linux/amd64** and
**linux/arm64** into `dist/`:

```
dist/dockervm-<version>-linux-amd64.tar.gz   # dockervm + dockervm-init
dist/dockervm-<version>-linux-arm64.tar.gz   # dockervm + dockervm-init
dist/checksums.txt                            # sha256 of both tarballs
```

Extract a tarball and keep both binaries side by side — the CLI locates
`dockervm-init` next to its own executable (override with `--init-binary`).
These tarballs are what you drop into a CI pipeline or copy to a build host.

[`.github/workflows/ci.yml`](.github/workflows/ci.yml) runs on every push/PR:
`go vet` + `go test -race`, then `make dist` with the tarballs uploaded as a
workflow artifact. Pushing a `v*` tag additionally creates a GitHub release
with the tarballs and checksums attached.

## Status

Local setup and the first end-to-end test procedure (Arch Linux dev machine,
Debian CI/runtime hosts): [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md).

The core pipeline is implemented: `build` (Dockerfile/image → raw/qcow2 VM
image with configurable disk size, for **x86-64 and aarch64**), `run` (local
QEMU/KVM with LAN bridge networking and a busybox shell mode), `nomad` (job
generation with bridge networking and static-IP overrides; the job type is
derived from the image's restart policy — `always` → service, one-shot
policies → batch so finished workloads are not rerun), plus the static
`dockervm-init` PID 1 with guest network
configuration (DHCP/static), app restart supervision, and an OpenSSH server
with post-quantum key exchange (`--ssh`), root password, and authorized keys.
All commands support YAML config files (`dockervm.yaml`) with flag override
precedence, and versatile help (`dockervm help`, `--llm`, `--format json`).
Everything is covered by unit tests that mock the external tool invocations;
an end-to-end boot test on a real KVM host is the next milestone. See
[docs/design.md](docs/design.md) for architecture and known limitations.

## License

TBD

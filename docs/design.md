# dockervm design

## Goals

1. Input: any `Dockerfile` or existing Docker image reference.
2. Output: a tiny bootable VM image with a **configurable virtual disk size**.
3. Targets:
   - local QEMU/KVM (`dockervm run`),
   - **Nomad** (scheduling VMs as tasks).

   The raw/qcow2 images can also be imported into other hypervisors manually
   (e.g. Proxmox `qm importdisk`).
4. Builds must run **without root** on the build host (no mounts, no loop devices).
5. Images target **x86-64 or aarch64** (`--arch`, default: build host's arch).
   The target arch selects the ESP bootloader path (BOOTX64.EFI /
   BOOTAA64.EFI), bootloader/firmware candidates, kernel console
   (ttyS0 / ttyAMA0), and QEMU binary/machine (qemu-system-x86_64/q35 /
   qemu-system-aarch64/virt) — centralized in `internal/arch`. Guest
   binaries (dockervm-init, busybox, sshd) are ELF-checked against the
   target arch so cross-arch mistakes fail loudly instead of producing
   unbootable images.

Non-goals (for now): running Docker *inside* the VM, live migration, GPU passthrough,
Windows images, daemonless image builds (skopeo/umoci support is a possible later addition).

## Pipeline

```
┌──────────────┐   docker build / pull    ┌───────────────┐
│ Dockerfile   │ ───────────────────────► │ Docker image  │
│ or image ref │                          └──────┬────────┘
└──────────────┘                                 │
                          ┌──────────────────────┴─────────────────┐
                          │ docker export (rootfs tar)             │ docker inspect
                          │                                        │ (entrypoint/cmd/env/workdir/user)
                          ▼                                        ▼
                  ┌───────────────┐                      ┌──────────────────┐
                  │ rootfs dir    │ ◄── inject ───────── │ /dockervm/       │
                  │               │   dockervm-init      │ config.json      │
                  │               │   (static PID 1)     │ dockervm-init    │
                  └───────┬───────┘                      └──────────────────┘
                          │ mkfs.ext4 -d <rootfs> -E offset=... (no root needed)
                          ▼
┌──────────────────────────────────────────────────────────────┐
│ disk.img (raw, sparse)             total size = --disk-size  │
│ ┌────────────┬─────────────────────────────────────────────┐ │
│ │ GPT header │ ESP (FAT32, default 128 MiB)                │ │
│ │ 1 MiB      │  EFI/BOOT/BOOTX64.EFI   (systemd-boot)      │ │
│ │            │  vmlinuz                 (kernel)           │ │
│ │            │  initramfs.img           (optional)         │ │
│ │            │  loader/loader.conf, loader/entries/*.conf  │ │
│ ├────────────┼─────────────────────────────────────────────┤ │
│ │            │ root (ext4) = rest of disk                  │ │
│ │            │  your image's rootfs + /dockervm/*          │ │
│ └────────────┴─────────────────────────────────────────────┘ │
└──────────────────────────────────────────────────────────────┘
                          │ qemu-img convert -O qcow2 (optional)
                          ▼
              disk.img (raw)  +  disk.qcow2  +  vmlinuz  +  build-manifest.json
```

## Disk layout

- Sector size 512, all partitions 1 MiB-aligned, GPT.
- Partition 1: EFI System Partition (type GUID `C12A7328-F81F-11D2-BA4B-00A0C93EC93B`),
  default 128 MiB (`--esp-size`).
- Partition 2: Linux filesystem (type GUID `0FC63DAF-8483-4772-8E79-3D69D8477DE4`),
  fills the remainder of the `--disk-size` disk.
- Both partition UUIDs are fixed at build time and recorded in the manifest; the kernel
  cmdline uses `root=PARTUUID=<uuid>` so the image boots regardless of whether the disk
  appears as `/dev/vda`, `/dev/sda`, etc. (virtio-blk, virtio-scsi, AHCI).

## Boot chain

1. UEFI firmware (OVMF/AAVMF) loads `EFI/BOOT/BOOTX64.EFI` (x86-64) or
   `EFI/BOOT/BOOTAA64.EFI` (aarch64) — the UEFI *fallback path*, so no
   NVRAM/efibootmgr setup is needed on any target (QEMU, Nomad host, or any other hypervisor).
2. systemd-boot reads `loader/entries/dockervm.conf` and boots the kernel with:

   ```
   root=PARTUUID=<uuid> rootfstype=ext4 rw rootwait init=/dockervm-init console=ttyS0
   ```
   (aarch64 images use `console=ttyAMA0`; the cmdline is generated per target arch.)

3. `dockervm-init` (static Go binary, PID 1 inside the VM):
   - mounts `/proc`, `/sys`, `/dev` (devtmpfs), `/tmp`, `/run`, and `devpts`
     on `/dev/pts` (plus a `/dev/ptmx` symlink — needed for interactive SSH
     sessions),
   - sets the hostname and a minimal `/etc/hosts`,
   - configures the guest NIC with the injected busybox: loopback up, first
     non-lo interface up, then DHCP (`udhcpc` in the background, lease applied
     by `/etc/udhcpc/dockervm.script`) or a static address/gateway/DNS,
   - starts the OpenSSH server (`sshd -D -e`) as a supervised background
     service when SSH is enabled — restarted if it exits, unless a shutdown
     is in progress,
   - reads `/dockervm/config.json` (entrypoint, cmd, env, workdir, user,
     network, restart policy, SSH — captured from the Docker image config and
     build flags at build time),
   - starts the workload as a child process, forwards signals, reaps zombies
     (tini-style), and restarts it according to the restart policy
     (`always` / `on-failure` / `no`, exponential backoff capped at 30s,
     optional retry cap). A shutdown signal stops the restart loop.
   - powers the VM off when the workload exits for good.

   Kernel cmdline overrides (`dockervm.net=`, `dockervm.ip=`, `dockervm.gw=`,
   `dockervm.dns=`, `dockervm.hostname=`, `dockervm.shell=1`, `dockervm.ssh=0|1`)
   take precedence over the baked-in config. `dockervm.shell=1` starts an
   interactive busybox shell with a controlling TTY instead of the workload.

   Kernel requirement: `virtio_pci`, `virtio_blk` (or the storage driver of
   the target), `virtio_net`, and `ext4` **built into the kernel**, or an
   initramfs providing them (`--initramfs` flag; systemd-boot passes it as
   `initrd`).

   Direct kernel boot (QEMU `-kernel/-initrd/-append`, no OVMF needed) is supported by
   `dockervm run` for fast local iteration and by Nomad job generation.

## Why not root on the build host

Every mutation happens on a regular file:

| Step | Tool | Rootless mechanism |
|---|---|---|
| create sparse raw disk | Go `truncate` | plain file |
| partition GPT | `sfdisk disk.img` | operates on files |
| rootfs ext4 | `mkfs.ext4 -E offset=<bytes> -d <dir> disk.img <blocks>` | `offset=` + `-d` populate |
| ESP FAT32 | `mkfs.vfat --offset <sector> disk.img <blocks>` | `--offset` |
| ESP files | `mcopy -i disk.img@@<bytes> ...` | mtools offset syntax |
| qcow2 | `qemu-img convert` | plain file |

## Targets

### Local QEMU/KVM

`dockervm run out/` builds a `qemu-system-x86_64` invocation:
`-machine q35,accel=kvm -cpu host -m <mem> -smp <n> -drive file=disk.img,format=raw,if=virtio
-netdev bridge,id=net0,br=<bridge> -device virtio-net-pci,netdev=net0 -nographic`,
booting either via OVMF (`--firmware`) or direct kernel boot (default, fastest).
Networking is **LAN bridge only**: the VM is attached to a host bridge via
qemu-bridge-helper and gets a real LAN IP (guest DHCP or static). The host
needs an existing bridge and permission for qemu-bridge-helper to create tap
devices. `--net none` disables networking; `--shell` boots into a busybox
shell.

### Nomad

`dockervm nomad` generates a job using the built-in `raw_exec` driver (no plugin
required; needs `driver.raw_exec.enabled = true` on clients) that downloads the image
via an `artifact` stanza and execs QEMU with the same argument construction as
`dockervm run`, including bridge networking. Both disk formats work: `--format qcow2`
(or `nomad.format: qcow2`) emits `-drive ...,format=qcow2` and QEMU reads qcow2
natively, so clients need no qemu-img. Format selection is **strict** for Nomad: if the
requested format is missing from the build output, generation fails instead of silently
falling back, because the artifact URL and the drive path must agree.

**Job type** is derived from the image's restart policy (recorded in the manifest):
`restart.always` → `type = "service"` (the VM runs forever; Nomad restarts it if it
dies), while `on-failure`/`no` → `type = "batch"`. This matters because the guest
powers off when a one-shot workload finishes: as a *service*, Nomad would rerun the
finished workload; as a *batch* job, a clean poweroff marks the job completed. The QEMU
binary and machine type come from the manifest's arch field, so clients must match the
image architecture.

**Boot modes**: by default the all-in-one disk image is booted via OVMF — kernel and
bootloader live in the image's EFI system partition, so only the disk artifact is
needed. `--kernel-url` opts into direct kernel boot (no OVMF required on the client,
faster boot), which downloads the kernel/initramfs as additional artifacts.

**Artifact paths** (verified against the Nomad docs): artifact stanzas use
`mode = "file"` with `destination = "local/<name>"`, and QEMU references the same
`local/<name>` paths relative to the task working directory (the cwd of raw_exec
tasks). This deliberately avoids `${NOMAD_TASK_DIR}`, whose meaning differs across
task drivers (hashicorp/nomad#8919), and avoids the default directory-style
destination, which would nest downloads under a directory named after the file.
`--artifact-checksum` adds a Nomad artifact checksum for the disk image. Static
per-deployment IPs are injected as kernel cmdline overrides
(`--vm-ip/--vm-gateway/--vm-dns`, requires `--kernel-url`); otherwise the guest uses
DHCP. Service discovery uses the VM's LAN IP directly.

## SSH access: OpenSSH with post-quantum key exchange

The guest SSH server is **OpenSSH ≥ 9.0**, not dropbear. Dropbear has no
post-quantum algorithm support at all. Version facts (openssh.org/pq.html):
`sntrup761x25519-sha512` exists since 9.0 (default since then);
`mlkem768x25519-sha256` was added in **9.9** and became the default in
**10.0**; 10.1 warns on non-PQ connections; the sshd-session binary was
split out of the listener in **10.0**.

**Scope of the PQ protection, honestly stated:** it covers **key exchange
only** — session confidentiality against "harvest now, decrypt later"
attackers with a future quantum computer. Host-key and user authentication
signatures remain classical (ed25519/RSA); post-quantum signature algorithms
(ML-DSA / FIPS 204) are not yet supported by OpenSSH.

### Build-time injection

`--ssh` enables SSH. The build then:

1. Locates `sshd` on the build host (`--sshd` to override) and **enforces
   OpenSSH ≥ 9.0** (`sshd -V`); older versions are rejected because they
   have no PQ key exchange at all.
2. On **≥ 10.0 only**, locates `sshd-session` (`--sshd-session` to
   override); on 9.x no session binary exists and none is copied.
3. Copies `sshd` (and `sshd-session` when present) plus their **entire
   shared-library closure** (parsed from `ldd`, including the dynamic
   loader) into the rootfs at the same absolute paths, so the loader and
   sshd's re-exec of sshd-session work unchanged.
4. Generates host keys on the build host via `ssh-keygen` (ed25519 and
   RSA-3072) into `/etc/ssh/`. Keys are per-image: all VMs built from the
   same image share host keys (per-boot generation is future work).
5. Writes a generated, **version-aware** `/etc/ssh/sshd_config` — mlkem768
   is only listed when the host sshd supports it (≥ 9.9), because sshd
   rejects unknown algorithm names at startup:

   ```
   KexAlgorithms mlkem768x25519-sha256,sntrup761x25519-sha512@openssh.com,curve25519-sha256,curve25519-sha256@libssh.org   # >= 9.9
   KexAlgorithms sntrup761x25519-sha512@openssh.com,curve25519-sha256,curve25519-sha256@libssh.org                              # 9.0–9.8
   PermitRootLogin prohibit-password    # or "yes" with --ssh-password-auth
   PasswordAuthentication no            # or "yes" with --ssh-password-auth
   UsePAM no                            # minimal images have no PAM
   Subsystem sftp internal-sftp
   ```
6. Ensures the `sshd` privilege-separation user exists in `/etc/passwd`
   (mandatory since OpenSSH 7.5). The privsep directories (`/run/sshd`,
   `/var/empty`) are created at boot by dockervm-init because `/run` is tmpfs.

### Authentication

- **Public keys**: `--ssh-authorized-key <key>` (repeatable; `@file` reads
  one key per line) writes `/root/.ssh/authorized_keys` (0700/0600).
- **Root password**: `--root-password` or `--root-password-file` (recommended
  over the CLI flag, which lands in shell history). The password is hashed on
  the build host with `openssl passwd -6 -stdin` (SHA-512 crypt, password via
  stdin so it never appears in process arguments) and only the hash is
  written to `/etc/shadow`. The plaintext is never stored; the manifest
  records only `rootPasswordSet: true`. The password is used by SSH password
  auth (when `--ssh-password-auth` is set), `su`, and any in-guest tooling.
  There is no console getty — the serial console runs the workload or the
  `--shell` busybox shell directly.
- Key-only is the default (`PasswordAuthentication no`,
  `PermitRootLogin prohibit-password`); `--ssh-password-auth` enables
  password logins including root.

### Runtime

`dockervm-init` starts `sshd -D -e -f /etc/ssh/sshd_config` (foreground, logs
to the serial console) as a supervised background service before starting the
workload, and restarts it if it exits. `dockervm.ssh=0` on the kernel cmdline
disables SSH at boot without rebuilding. With LAN bridge networking, the
server is simply reachable at `<vm-ip>:<port>` — `ssh root@<vm-ip>`.

## Repository layout

```
cmd/dockervm/        CLI: build, run, nomad
cmd/dockervm-init/   static PID-1 init injected into the VM
internal/
  arch/              target architectures: ESP paths, firmware/bootloader candidates,
                     console, QEMU binary/machine, ELF arch validation
  build/             end-to-end pipeline orchestration
  config/            YAML config file schema, strict loading, discovery
  help/              versatile help data + text/markdown/JSON/LLM renderers
  logging/           slog setup (levels, text/json formats) for the CLI
  busybox/           static busybox detection + injection (shell, udhcpc script)
  ssh/               OpenSSH injection: sshd + sshd-session + library closure,
                     host keys, PQ sshd_config, version enforcement
  rootpw/            root password hashing (openssl SHA-512 crypt) into /etc/shadow
  passwdutil/        /etc/passwd + /etc/shadow editing helpers
  testutil/          shared test helpers (crafted ELF headers)
  size/              human-readable size parsing (512M, 2G, ...)
  disk/              partition layout math + image construction (sfdisk/mkfs/mtools)
  runner/            external command execution (real + recording mock for tests)
  docker/            build/pull/export/inspect via the docker CLI
  boot/              ESP population, systemd-boot entries, kernel detection
  initconfig/        /dockervm/config.json schema
  manifest/          build-manifest.json schema
  qemu/              QEMU argv construction
  nomad/             Nomad job generation
```

Build/CI: `Makefile` targets `build`, `test`, `vet`, `install`, and `dist`
(static stripped linux/amd64 + linux/arm64 tarballs with both binaries side by
side, plus `dist/checksums.txt`);
`.github/workflows/ci.yml` runs vet + `go test -race`, builds dist artifacts on
every push/PR, and creates a GitHub release on `v*` tags.

One external Go module dependency: **gopkg.in/yaml.v3** (YAML config files).
Everything else is stdlib. All external tool invocations go through
`internal/runner`, which is why the whole pipeline is unit-testable without
Docker/QEMU installed.

## Config files and help

Every command accepts `--config FILE` (YAML). Without it, `./dockervm.yaml`
or `./dockervm.yml` in the current directory is used when present.

- **Precedence**: explicit CLI flags > config file > built-in defaults.
  Implemented by deriving each flag's default value from the config section,
  so the standard flag package applies overrides naturally. Booleans and ints
  in the schema are pointers so an explicit `false`/`0` in the file is
  respected rather than treated as unset.
- **Strict parsing**: `yaml.Decoder.KnownFields(true)` rejects unknown fields
  so typos fail loudly. Empty files are valid (empty config).
- **Schema**: `internal/config` mirrors every command's options
  (`build`, `run`, `nomad` sections). Sizes and durations stay
  strings (`2G`, `1s`) and are parsed with the same code paths as flags.
- **Help**: `internal/help` renders one curated data set as per-command text,
  a config field reference, comprehensive LLM-optimized markdown
  (`dockervm help --llm`), and structured JSON (`--format json`). A
  reflection-based test guarantees every YAML field in `internal/config` is
  documented in the help data (and vice versa).

## Rootfs extraction and file ownership

`docker export` produces a tar of the flattened container filesystem. The
pipeline unpacks it with the system `tar` in one of three modes
(`--extraction`):

- `root` — `tar --same-owner --numeric-owner` (when building as root);
- `fakeroot` — extraction under `fakeroot -s <state>`, then `mkfs.ext4 -d`
  under `fakeroot -i <state>` so the ownership recorded by fakeroot lands in
  the ext4 inodes (rootless, recommended);
- `plain` — no ownership preservation; every file belongs to the build user.
  The manifest records `ownershipPreserved: false` and a warning.

`auto` (default) picks root → fakeroot → plain based on what is available.

## Logging

The CLI uses structured logging (`log/slog`, stdlib) via `internal/logging`:

- Diagnostics go to **stderr**; product output (generated job files, import
  scripts, build summaries) stays on **stdout**.
- Default level is **Warn** (quiet Unix-style runs); `--verbose` enables
  Info/Debug, and `--log-format json` emits structured JSON for CI log
  aggregation. Both are CLI-only flags (not config keys).
- `internal/runner` logs every external command at Debug level, so
  `--verbose` shows the exact sfdisk/mkfs/mtools/docker invocations.
- The build pipeline logs phases (image ensure, export, extraction mode,
  image construction, completion) at Info and surfaces every manifest
  warning via `slog.Warn` as well as recording it in the manifest.
- Inside the VM, `dockervm-init` keeps its dependency-free `logf` but adds
  an **uptime prefix** (`dockervm-init [+12.3s] ...`) so boot events can be
  correlated on the serial console.

## Open questions / future work

- Daemonless builds (skopeo + umoci) for rootless/CI environments without a Docker daemon.
- Generating a minimal initramfs in pure Go (newc writer) so modular distro kernels work
  out of the box.
- Per-boot SSH host key generation inside the guest (needs a static ssh-keygen or
  build-time key scratch space) so every VM gets unique host keys.
- Post-quantum **signatures** (ML-DSA) for SSH host/user keys once OpenSSH supports them;
  today only key exchange is post-quantum.
- SSH hardening options: per-user accounts, AllowUsers, custom KexAlgorithms/ciphers
  flags, audit logging targets.
- Firmware-assisted secure boot / UKI packaging (single signed EFI binary per VM).
- virtio-fs instead of a block rootfs for faster builds and smaller images.
- Workload exit-code propagation to the host (QEMU `isa-debug-exit` device + a guest
  port write) so `dockervm run` and Nomad can distinguish success from failure;
  today QEMU exits 0 on every guest poweroff.
- Graceful guest shutdown on `nomad stop` (QMP `system_powerdown` + a guest power
  button handler); today stopping the task kills QEMU without guest cleanup.
- Kernel `panic=-1` cmdline so panics reboot into `-no-reboot` (QEMU exits) instead
  of hanging forever.

## Known caveats

- **Cross-arch builds**: guest binaries must match `--arch` (verified via ELF
  headers at build time). Use the matching dist tarball's `dockervm-init`, a
  target-arch static busybox (`--busybox`), and note that `--ssh` injection needs
  a target-arch `sshd` (build on an ARM host for aarch64 images with SSH).
  aarch64 direct kernel boot expects an uncompressed `Image`.
- **Busybox applets replace same-named image binaries** (e.g. the image's
  `/bin/sh`) with busybox symlinks; entrypoints depending on the original tools
  may behave differently.
- **SSH host keys are build-time** and shared by all VMs from one image (warning
  emitted at build); per-boot keys are future work above.
- **udhcpc and sshd are supervised with exponential backoff** (1s…30s); a
  persistently failing service keeps retrying rather than hot-looping or giving up.

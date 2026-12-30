# Development handoff: local setup & first E2E test

Target audience: developing on **Arch Linux x86_64**, running the produced
artifacts in **CI on Debian**. This works because everything dockervm
produces is distro-independent: static Go binaries plus self-contained disk
images (kernel + bootloader live inside the image's ESP). The build host's
distro only matters for the *tools* listed below, not for the artifacts.

Latest state: `main` is ahead of the `v0.1.0` release with the design-review
batch (aarch64 support, Nomad job-type derivation, init supervision fixes,
progress output). Validate on real hardware, then tag `v0.2.0`.

## 1. Development machine: Arch Linux x86_64

```sh
sudo pacman -Syu
sudo pacman -S go git make base-devel \
  docker busybox fakeroot util-linux e2fsprogs dosfstools mtools \
  qemu-img qemu-system-x86 ovmf systemd openssh openssl
```

Notes:

- **Go ≥ 1.27** is required (`go version` to check; Arch rolling is typically
  newer, so the packaged `go` is fine).
- `systemd` provides `systemd-bootx64.efi` at
  `/usr/lib/systemd/boot/efi/` — autodetected at build time.
- `ovmf` provides `/usr/share/ovmf/x64/OVMF_CODE.fd` — autodetected by
  `dockervm run` (Arch paths are in the candidate list). OVMF is only needed
  on machines that *boot* VMs, not on the build host.
- Arch's `busybox` (`/usr/bin/busybox`) is statically linked — verify with
  `file /usr/bin/busybox`. If it ever isn't, pass `--busybox <static build>`.
- Arch's kernel `/boot/vmlinuz-linux` is autodetected for direct kernel boot.

## 2. One-time host setup (root required once, then unprivileged runs)

```sh
# Docker daemon + group (the docker group is root-equivalent; use rootless
# podman instead if you want strictly unprivileged builds)
sudo systemctl enable --now docker
sudo usermod -aG docker $USER

# KVM access
sudo usermod -aG kvm $USER

# Bridge helper: setuid + ACL (replace virbr0 with your bridge name)
sudo chmod u+s /usr/lib/qemu/qemu-bridge-helper
echo "allow virbr0" | sudo tee /etc/qemu/bridge.conf
sudo chown root:kvm /etc/qemu/bridge.conf
sudo chmod 640 /etc/qemu/bridge.conf

# LAN bridge — wired Ethernet only (Wi-Fi cannot do L2 bridging, see §5)
sudo ip link add name virbr0 type bridge
sudo ip link set virbr0 up
# Enslave your Ethernet interface (e.g. enp3s0) via your network manager
# (systemd-networkd / NetworkManager) so it survives reboots.
```

Log out and back in after the group changes.

## 3. Build & unit-test (no root, no Docker, no KVM needed)

```sh
git clone https://github.com/bkaOG/dockervm && cd dockervm
make build   # bin/dockervm + bin/dockervm-init (static, host arch)
make test    # full unit suite; all external tools are mocked
make vet
```

## 4. First end-to-end test (the milestone the sandbox could not do)

1. **Build an image** (watch the `==>` progress lines on stderr):

   ```sh
   bin/dockervm build --image nginx:alpine -o out/nginx --format both
   ```

   Output: `disk.img`, `disk.qcow2`, `vmlinuz`, `build-manifest.json`.

2. **Boot it on the LAN bridge:**

   ```sh
   bin/dockervm run out/nginx --bridge virbr0
   ```

   The serial console shows `dockervm-init [+x.xs]` logs: mounts, udhcpc
   lease, workload start. The guest gets a **real LAN IP via DHCP** — find it
   in your router's client list or via `ip neigh`.

3. **Verify the workload:** `curl http://<vm-ip>/` from another machine
   (nginx answers on port 80; exposed ports are recorded in the manifest).

4. **SSH test** (post-quantum KEX):

   ```sh
   bin/dockervm build --image nginx:alpine -o out/nginx-ssh --ssh \
     --ssh-authorized-key ~/.ssh/id_ed25519.pub
   bin/dockervm run out/nginx-ssh --bridge virbr0
   ssh root@<vm-ip>
   ```

5. **Shell test:** `bin/dockervm run out/nginx --shell` — interactive busybox
   shell on the serial console (direct kernel boot).

6. **Restart-on-crash test:** build an image whose command exits immediately
   (e.g. `alpine`'s default `/bin/sh` without a tty) with
   `--restart always --restart-max-retries 3` and watch the serial log show
   restarts with exponential backoff.

7. **Nomad (optional):** serve `out/` over HTTP, then
   `bin/dockervm nomad out/nginx --artifact-url https://<host>/disk.img > job.hcl`
   and `nomad job run job.hcl` on a client with `raw_exec` enabled and the
   same bridge-helper setup as §2. The job type is derived from the image's
   restart policy (`always` → service, one-shot → batch).

8. **aarch64 cross-build (optional):** `bin/dockervm build --arch aarch64 ...`
   with `--init-binary` and `--busybox` pointing at **arm64** binaries (e.g.
   from the `linux-arm64` dist tarball). The build ELF-checks both and fails
   loudly on mismatch.

## 5. CI / runtime hosts: Debian

The artifacts need no Go toolchain and no build tools — only a QEMU runtime:

```sh
apt install qemu-system-x86 ovmf qemu-utils   # runtime only
# Optional on build runners (Go ≥ 1.27 from go.dev or backports — Debian's
# packaged golang is usually too old for this repo's go.mod):
apt install docker.io busybox-static fakeroot util-linux e2fsprogs \
  dosfstools mtools openssh-server openssl
```

Debian specifics:

- OVMF is at `/usr/share/OVMF/OVMF_CODE.fd` — this is also the **default
  `--firmware` path** in generated Nomad jobs, so Debian clients work out of
  the box.
- Bridge helper: `chmod u+s /usr/lib/qemu/qemu-bridge-helper` plus
  `allow <bridge>` in `/etc/qemu/bridge.conf` (same as Arch §2).
- `busybox-static` provides `/bin/busybox` (static) for image builds.
- The static `dockervm`/`dockervm-init` dist tarballs (linux/amd64 +
  linux/arm64, with `checksums.txt`) run on any Linux — use them in CI
  instead of building from source when you don't need a custom build.

## 6. Troubleshooting

| Symptom | Fix |
|---|---|
| `busybox ... not a static ELF` warning | `file /usr/bin/busybox`; pass `--busybox` with a static build |
| `OVMF firmware not found` on `run` | `--firmware /usr/share/ovmf/x64/OVMF_CODE.fd` (Arch) or `/usr/share/OVMF/OVMF_CODE.fd` (Debian) |
| `kernel not found` on `run` | direct kernel boot needs `vmlinuz` next to the disk (copied at build); or boot via `--firmware` (UEFI) |
| bridge helper `access denied` | setuid bit, `allow <bridge>` in `/etc/qemu/bridge.conf`, file `root:kvm 640`, group membership (re-login) |
| `/dev/kvm` missing | `lsmod \| grep kvm` (load `kvm_intel`/`kvm_amd`), `kvm` group; otherwise QEMU falls back to slow TCG |
| docker `permission denied` | `docker` group + re-login, `systemctl status docker` |
| no network in guest on Wi-Fi | 802.11 cannot do L2 bridging — use `--net none` for local tests, or a wired Ethernet bridge |
| guest gets no DHCP lease | bridge has no uplink/DHCP server; check the bridge's enslaved interface and your LAN's DHCP |
| `mkfs.vfat` warnings: `block count mismatch` / `Number of clusters for 32 bit FAT is less then suggested minimum` | **Benign.** The ESP is intentionally smaller than the space after its offset (the partition table bounds it), and the FAT32 cluster minimum is advisory — Linux and OVMF accept small ESPs without issue |
| build fails, partial `disk.img` disappears | intended: failed builds remove partial images so no bootable-looking artifact is left behind; fix the error and rebuild |

## 7. Workflow

- Run `make test` and `make vet` before pushing. CI (GitHub Actions) runs
  `go vet` + `go test -race` + `make dist` on every push to `main` and on PRs.
- Releases: `git tag -a vX.Y.Z -m "..." && git push origin vX.Y.Z` — CI
  builds the dist tarballs (linux/amd64 + linux/arm64) and publishes a GitHub
  release with `checksums.txt`.
- See [../README.md](../README.md) for usage and [design.md](design.md) for
  architecture, caveats, and future work.

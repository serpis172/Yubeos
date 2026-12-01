# Module: Virtual Machines (vms)

Route `/vms` · Roles: read = any signed-in user; create/start/stop = admin; delete and console also need a recent
step-up (delete additionally requires the typed name) · Backend: `internal/vms` + `vm.*` methods in
`internal/privd` · API: [`/vms*`](../API.md#virtual-machines) · On disk: `/var/lib/yubeos/vms` (disks) and
`/var/lib/yubeos/isos` (install media)

The section turns a Yubeos box into a small virtualization host: list the libvirt domains with their live
utilisation, create one with the CPU/RAM/GPU/disks you choose, start it, shut it down (ACPI), force it off, open its
serial console in the browser, or delete it. libvirt stays the source of truth — `virsh` shows exactly what the
page shows.

## 1. Information architecture

```
Virtual Machines
├── Machines     (state, OS label, vCPU/RAM, live CPU/RSS, every disk, ISO, GPU, autostart)
│                actions: console · start · shutdown · force stop · delete
├── New machine  (name, OS label, vCPUs, memory, primary disk, up to 3 data disks, GPU model, ISO, start now)
└── Host status  (available, hypervisor version, disk/ISO directories)
```

## 2. Model

| Field | Meaning |
|---|---|
| `name` | `^[a-z]([a-z0-9-]{0,29}[a-z0-9])?$` — 1–31 characters, lowercase, starts with a letter, no trailing hyphen; also the libvirt domain name and the base of the disk file names |
| `state` | Normalised to `running`, `stopped` (libvirt `shut off`), `paused`, `crashed`, `unknown` |
| `os` | Free-text label (≤ 60 printable characters) chosen at creation and stored as the domain `<title>`; libvirt itself does not detect the guest OS |
| `vcpus` | 1–32, default 2 |
| `memoryMiB` | 256–262144 MiB, default 2048 |
| `diskGiB` | Primary disk, 1–4096 GiB, default 20, sparse qcow2 (`preallocation=metadata`) |
| `extraDiskGiB[]` | Up to 3 additional data disks, each 1–4096 GiB |
| `gpu` | `none` (no video device), `virtio` (2D, default) or `virgl` (virtio with `accel3d`). There is **no PCI passthrough**: binding a host GPU to `vfio-pci` is host-wide and needs its own confirmation flow |
| `disks[]` | Every disk with `target` (`vda`, `vdb`, …), `path`, `sizeGiB` and `usedGiB` (allocated, from `virsh domstats`) |
| `stats` | `cpuPct` (usage since the previous list sample) and `memUsedMiB` (guest RSS on the host); zero for a stopped machine |
| `iso` | Base name of an image in `/var/lib/yubeos/isos`; a path is rejected. Optional |
| `start` | Start the domain immediately after `virsh define` (default true in the UI) |
| `autostart` | Read from `virsh dominfo`; there is no UI to change it yet |

Disk names are `<name>.qcow2` (primary) and `<name>.data1.qcow2`…`<name>.data3.qcow2` (data disks). A dot is not
allowed in a domain name, so a data disk can never collide with the primary disk of another machine.

"Delete" removes the domain **and** every disk this module created for it. The API requires the name typed back and
a recent step-up, the same two-step guard used for pool destroy
([SECURITY §4.3](../SECURITY.md#43-step-up-confirmation-for-destructive-operations)); the page opens the step-up
dialog itself before sending the request.

## 3. Created domain

The helper renders the domain XML itself from the validated fields (no caller-supplied XML):

- `<domain type='kvm'>`, `x86_64` HVM, ACPI/APIC; `<title>` carries the OS label.
- Virtio disks on `vda`, `vdb`… (primary first, then the data disks).
- Optional SATA CD-ROM on `sda` with the ISO; boot order `cdrom` then `hd`, otherwise `hd` only.
- One interface on the libvirt `default` NAT network, virtio model.
- Video according to `gpu`; `none` leaves the guest headless.
- VNC bound to `127.0.0.1` with an automatic port (not proxied by the API; reach it through an SSH tunnel).
- `<console type='pty'/>`: the serial console the browser uses.

## 4. HTTP API

| Method | Path | Notes |
|---|---|---|
| GET | `/vms` | `{items[]}` with disks and live stats, sorted by name |
| GET | `/vms/host` | `{available, reason?, version?, diskDir, isoDir, network, isos[]}`; `available:false` is a normal answer, not an error |
| POST | `/vms` | admin: `VMCreate` → `201 VM`; `409` when the name exists, `422` for invalid fields or an unknown ISO, `503` when libvirt is unavailable |
| POST | `/vms/{name}/action` | admin: `{action: start\|shutdown\|stop\|reboot}` → `202`; `stop` is `virsh destroy` (forced power-off), `shutdown` is ACPI and needs a guest that reacts to it |
| DELETE | `/vms/{name}?name=<name>` | admin + step-up: undefines the domain (stopping it first if running) and removes its disks → `204` |
| POST | `/vms/{name}/console` | admin + step-up: opens `virsh console` and returns `{id}` (single use, 2 min). A WebSocket cannot read a 403, so the step-up check lives here |
| WS | `/ws/vms/console/{id}` | attaches to the console opened above. Binary frames are raw TTY bytes in both directions; text frames carry `{"t":"resize","cols","rows"}`. Closing the socket terminates `virsh console` |

## 5. Privilege boundary

`yubeosd` never runs `virsh` or `qemu-img`. The helper (`yubeos-priv`, root) registers eight typed methods:

| Method | Class | What it does |
|---|---|---|
| `vm.host` | read | checks `virsh`, the daemon and lists `/var/lib/yubeos/isos` |
| `vm.list` | read | `virsh list --all --name`, then `dumpxml`/`domstate`/`dominfo`/`domstats` per domain |
| `vm.create` | mutate | validates again, creates every qcow2 disk, writes the XML, `virsh define`, optional `virsh start` |
| `vm.action` | mutate | allow-listed `start`/`shutdown`/`destroy`/`reboot` for an existing domain |
| `vm.delete` | destructive | `destroy` if needed, `undefine`, removes `<name>.qcow2` and `<name>.dataN.qcow2` |
| `vm.console` | mutate | `virsh console <name> --force` on a fresh PTY; the master travels back over `SCM_RIGHTS` |
| `vm.console.resize` | mutate | forwards the terminal size to the helper-owned PTY |
| `vm.console.kill` | mutate | ends that console (idempotent); the daemon calls it when the socket closes |

Nothing accepts a command line, a path outside the two managed directories, or a domain name that does not match
the naming rule. A failed create removes the disks it just made; a failed start undefines the fresh domain.

## 6. As-built notes

- **Service (`internal/vms`):** `Backend` interface with two implementations — `Priv` (helper RPC, maps
  `not-found`/`invalid-params`/`unavailable` codes to `ErrNotFound`/`ErrInvalid`/`ErrUnavailable`; console file
  descriptors through `CallFD`) and `Mock` (three domains with fake stats and an echoing console, used by `--demo`
  and the tests). Validation runs in the service (HTTP 422) and again in the helper.
- **Host probing:** `virsh version` supplies the hypervisor line; `virsh list --all --name` proves the daemon is
  reachable; a missing `virsh` or an unreachable daemon yields `available:false` with a readable reason instead of
  a 5xx, so the page still renders.
- **Inventory and utilisation:** the XML is parsed with `encoding/xml` (no text scraping). `virsh domstats
  <name> --state --cpu-total --balloon --block` supplies `cpu.time`, `balloon.rss` and per-disk `allocation`. CPU
  percentage is the delta between two `vm.list` samples, so the first sample after a restart reports 0; without a
  balloon driver RSS can be absent and the memory figure stays 0. Disk size is the qcow2 apparent size.
- **Console:** `virsh console --force` runs in a helper-owned PTY; the daemon only pumps bytes and forwards resize.
  The guest must expose a serial console on `ttyS0` (many installers do; a graphical-only guest shows nothing).
  The browser renders it with xterm.js, loaded only when the console is opened, and the page requires a step-up
  before the socket is opened: the POST opens the PTY and returns a one-time ticket, then the socket attaches to
  it. A ticket is valid for 2 minutes, is consumed by the first socket (the owner's only) and is closed by its own
  timer if nothing attaches, so an abandoned console cannot hold a PTY open; at most 16 tickets may wait at once
  (`429` beyond that). The ticket travels in the WebSocket path and therefore appears in the access log; it is
  single-use, short-lived and admin-only.
- **Packaging:** the AppArmor profile allows the libvirt socket (`/run/libvirt/**`), `/etc/libvirt/**` read access
  and the two managed directories.
- **No database:** domains live in libvirt and disks on the filesystem; there is nothing to migrate, and
  `virsh`/`ls` remain authoritative.
- **Tests:** `internal/api/vm_console_test.go` drives the console flow against the mock backend with the handlers'
  principals injected: ticket issuance, WebSocket attach and banner, single use, expiry after the 2-minute TTL
  (fake clock, no sleeping), a different owner refused and the ticket consumed, unknown/stopped machines and the
  pending-ticket cap. `make vm-test` (build tag `vmlab`) is the real-path smoke in a host with
  libvirt/KVM: it creates a throw-away domain with a qcow2 disk, waits for `running`, opens/resizes/kills the
  serial console, then stops and deletes it and checks the domain and its disks are gone. It skips when `virsh`,
  `qemu-img`, libvirt or `/dev/kvm` are missing.
- **Not verified here:** the build environment has no libvirt, KVM or `qemu-img`, so creation, utilisation,
  start/shutdown, console and deletion are covered by unit tests (validation, mock lifecycle, mock console, error
  mapping), by the handler tests above and by the XML renderer only. A real install with libvirt/QEMU, a guest that
  exposes ttyS0, and the AppArmor profiles still need the VM lab ([DEVELOPMENT §4](../DEVELOPMENT.md#4-vm-lab));
  note that libvirt's own QEMU AppArmor profile on Ubuntu/Debian must allow `/var/lib/yubeos/vms` before a domain
  there can start. VNC console proxying (noVNC), snapshots, autostart toggling, extra NICs and cloud-init are not
  implemented.

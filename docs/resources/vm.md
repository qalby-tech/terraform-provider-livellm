---
page_title: "livellm_vm Resource - livellm"
description: |-
  A machine — an Ubuntu terminal or desktop, a Debian or Fedora server, or Windows 11 or Windows Server — with ports, a stop time, placement, dedicated cores, devices, port groups and a private address.
---

# livellm_vm (Resource)

Creates a machine: Ubuntu by default, Debian or Fedora with `os`, or Windows
with `os = "windows"`. Terraform waits until the VM is up, then reports its
SSH address and the public URL of every exposed port. The SSH password is a
write-only argument; give the machine an SSH key of its own with `ssh_keys`,
and a stop time with `stop_after` when it is made for one job.

## Example Usage

```terraform
resource "livellm_vm" "dev" {
  name      = "dev-box"
  cpus      = 2
  memory_gi = 4
  disk_gi   = 40

  username            = "dev"
  password_wo         = var.vm_password
  password_wo_version = 1
  ssh_keys            = [file("~/.ssh/id_ed25519.pub")]

  # SSH and raw ports from anywhere; omit for no address outside the workspace.
  allow_cidrs = ["0.0.0.0/0"]

  port {
    name = "api"
    port = 3000
  }
}

output "ssh" { value = livellm_vm.dev.ssh }
output "api" { value = livellm_vm.dev.url }
```

A GUI desktop, reachable over VNC from the console:

```terraform
resource "livellm_vm" "workstation" {
  name      = "workstation"
  desktop   = true
  cpus      = 4
  memory_gi = 8
  disk_gi   = 60

  username            = "dev"
  password_wo         = var.vm_password
  password_wo_version = 1
}
```

A Debian server (or `"fedora"`). Debian and Fedora come as servers only:

```terraform
resource "livellm_vm" "worker" {
  name      = "worker"
  os        = "debian"
  cpus      = 2
  memory_gi = 4

  username            = "dev"
  password_wo         = var.vm_password
  password_wo_version = 1
}
```

Windows 11 (`windows_edition = "server"` for Windows Server 2025, Server Core:
a command line and no desktop). Windows installs itself on first start, which
takes 15 to 35 minutes; open it from the console's screen, with its Remote
Desktop file, or over SSH (PowerShell) with `ssh_keys`, like a Linux machine.
It needs a disk of at least 64 GiB and gets 64 when `disk_gi` is left out:

```terraform
resource "livellm_vm" "win" {
  name      = "win-lab"
  os        = "windows"
  cpus      = 4
  memory_gi = 8
  disk_gi   = 64

  username            = "admin" # not "Administrator": that name is Windows' own
  password_wo         = var.win_password
  password_wo_version = 1
  ssh_keys            = [file("~/.ssh/id_ed25519.pub")] # ssh -p PORT admin@HOST

  timeouts {
    create = "45m" # the default for Windows
  }
}
```

A machine for one job, stopped by the platform four hours after Terraform
creates it. Stopping keeps the disk; nothing is deleted:

```terraform
resource "livellm_vm" "ci" {
  name      = "ci-box"
  cpus      = 4
  memory_gi = 8
  disk_gi   = 40

  username            = "agent"
  password_wo         = var.vm_password
  password_wo_version = 1
  ssh_keys            = [var.ci_public_key]

  stop_after = "4h"
}

output "ci_stops_at" { value = livellm_vm.ci.expires_at }
```

The clock starts when Terraform creates the machine, starts it again, or when
`stop_after` changes — not on every apply, so editing a port doesn't push the
stop time back. Once the platform has stopped the machine, Terraform sees
`stopped` drift to `true`: the next apply starts it for another `stop_after`.
Set `stopped = true` to leave it off.

Placement is optional — by default LiveLLM picks the host:

```terraform
resource "livellm_vm" "eu" {
  name = "eu-box"
  # …credentials…

  placement_strategy = "region" # or "host" with placement_host
  placement_region   = "eu-1"
}
```

A machine that may reach a database or an object storage (reach only: nothing
is put into the machine, and nothing restarts; connect with the database's own
address and login):

```terraform
resource "livellm_vm" "worker" {
  name = "worker"
  # …credentials…

  database {
    name = livellm_storage.db.name
  }
}
```

With a backup each night, the last seven kept:

```terraform
resource "livellm_vm" "build" {
  name = "build-box"
  # …credentials…

  backup {
    schedule = "@daily"
    keep     = 7
  }
}
```

With dedicated cores: whole cores of its server for the machine alone, nothing
else runs on them, instead of shared (the default), which may be slower when
the server is busy. On servers whose cores have 2 threads, dedicated cores come
in pairs (`cpus` = 2, 4, 6…): the platform refuses another count at apply, in
its own words. A dedicated core counts as 2 of the plan's cores, and as 2 on
pay as you go. On servers whose cores run at different clock speeds, the cores
are all of one speed: `core_speed` asks for one, in MHz, and left out the
platform picks any cores of one speed that fit.
[`livellm_machine_cores`](../data-sources/machine_cores.md) lists the servers'
speeds and how many cores of each a new machine can get. Where every server
has one speed, leave `core_speed` out:

```terraform
resource "livellm_vm" "build" {
  name      = "build-box"
  cpus      = 8
  memory_gi = 16
  # …credentials…

  dedicated_cores = true
  core_speed      = 5700 # 5.7 GHz; optional
}

output "build_clock" { value = livellm_vm.build.running_core_speed } # 5700
output "build_cpu" { value = livellm_vm.build.running_cpu_model } # "Intel Core i9-14900K"
```

`running_core_speed` and `running_mixed_speeds` are for dedicated cores only:
shared cores aren't reserved and have no clock, so on a shared machine both
are null. `running_cpu_model` names the CPU of the server the machine runs on,
shared or dedicated.

A change reaches a running machine at its next restart (`stopped = true`,
then `false`). Left out of the configuration, each of the three keeps what the
machine has, the console's choice included. A
[replacement](../index.md#replacing-a-resource) makes a new machine, where the
ones left out are off again: its cores are shared unless the configuration
writes `dedicated_cores = true`. `dedicated_cores = false` makes
the cores shared again and clears `core_speed` and `mixed_speeds`; on shared
cores they are refused at plan time.

When the cores can't be had, the apply stops with the platform's words and
what to write instead:

| The platform says | What to write |
|---|---|
| "Only 6 cores at 5.7 GHz are available. Continue with mixed core speeds?" | `cpus = 6`, or `mixed_speeds = true` |
| "No server has 20 free cores of one speed. Continue with cores of mixed speeds?" | `cpus` = the most of one speed that fit (the error names it), or `mixed_speeds = true` |
| "No server this machine may run on has cores at 3 GHz." | a `core_speed` the servers have, or `0` for any one speed |
| that dedicated cores come in pairs on these servers, naming the counts that fit | `cpus` = one of them |
| "Only 4 dedicated cores are available." | `cpus = 4`, or `dedicated_cores = false` (shared cores) |

`mixed_speeds = true` keeps the count with cores that may run at different
speeds, and `running_mixed_speeds` then reads `true`; `false` asks for cores
of one speed again, which can be refused as above. A platform without
dedicated cores ignores the three settings: the apply warns ("Cores not kept
as written") and the cores stay shared.

Like every resource, a machine, shared or dedicated, needs room on a server it
may run on when it is new, started, grown or moved, else the apply stops with
"This server is full: it has no room for this machine." (or "No server has
room for this machine."): stop or shrink another resource, or give this one
fewer cores or less memory.

With a USB controller or device of the cluster's: `devices` names them by
id; [`livellm_machine_devices`](../data-sources/machine_devices.md)
lists them, with how many are free. Each is passed through to the machine,
which then stays on the server that has it, and a device is one machine's at
a time. A change reaches a running machine at its next restart. Left out,
the machine keeps what it has, the console's choice included;
`devices = []` removes them. A GPU is never a device: give the machine one of
the workspace's GPUs with `gpu` (a GPU named in `devices` is refused,
`gpu_not_a_device`):

```terraform
resource "livellm_vm" "studio" {
  name      = "studio"
  os        = "windows"
  cpus      = 8
  memory_gi = 32
  disk_gi   = 128
  # …credentials…

  devices   = ["station-usb"]
  gpu       = livellm_gpu_rental.studio.id
  time_zone = "Europe/Moscow"
}
```

A device the platform can't give is refused at apply in its words: one
another machine has ("The station's USB ports is in use by another machine (1
in the cluster)."), one not offered to the workspace, or an id the cluster doesn't
have.

`time_zone` (an IANA name) is the machine's zone when it is made; left out,
the cluster's zone, else UTC. After that the zone is the machine's own: change
it on the machine itself. Another `time_zone` on an existing machine is an
error at plan time, never a replacement; leaving it out keeps the machine as
it is. To make the machine anew in another zone, taint it first (`tofu taint`
or `terraform taint`) or rename it: `-replace` alone is refused while
`time_zone` differs. A refresh keeps the zone the machine was made with even
when the platform no longer lists it (an edit in the console leaves it out).

Ports published together, on the server's address (the host in `ssh`):
`port_groups`. A group keeps its ports' numbers inside the machine and
publishes each at its number plus the group's `offset`, which the platform
picks when the group is first saved and keeps for its life, so the gaps
between them stay. A mirrored group's numbers are the same inside and out,
Dynamic or Static. Dynamic: `count` numbers in a row the platform picks (FTP's
passive range); read them from its `ports`. Static: the exact numbers in
`ports` and no `count`, each inside the cluster's port range and free
([`livellm_node_ports`](../data-sources/node_ports.md) reads the range and the
workspace's numbers in it); the platform refuses a number outside the range
(`group_ports_outside_range`) or held by something else (`group_ports_taken`)
at apply. A Static group's protocols are the group's `tcp` and `udp`, for all
its ports. Its numbers are kept in the order written (the platform keeps them
sorted; the same numbers plan no change), and `count` reads back as their
number. A
game-streaming server (Moonlight with Sunshine or Apollo) takes a mirrored
group of 27, TCP and UDP: it tells Moonlight its own port numbers when a
stream starts, so they must match outside. Set the server's base port to the
group's first number plus 5, and add the machine in Moonlight at that port. A
group is open to any address unless its `allow_cidrs` names some:

```terraform
resource "livellm_vm" "studio" {
  name = "studio"
  # …

  port_groups = [
    { name = "moonlight", mirrored = true, count = 27, tcp = true, udp = true, allow_cidrs = ["203.0.113.0/24"] },
    { name = "ftp", mirrored = true, count = 10 },
    { name = "game", mirrored = true, udp = true, ports = [{ port = 30500 }, { port = 30501 }] },
  ]
}

output "moonlight" {
  # The address to add in Moonlight (the streaming server's base port is the
  # group's first number plus 5).
  value = "${split(":", livellm_vm.studio.ssh)[0]}:${livellm_vm.studio.port_groups[0].ports[0].port + 5}"
}

output "ftp_passive_ports" {
  value = [for p in livellm_vm.studio.port_groups[1].ports : p.port]
}
```

Left out, the machine keeps the groups it has, the console's included;
`port_groups = []` removes them. A port added to a group later is refused
when the group's offset can't take it (the number it would be published at
is taken): remove the group and add it again for a new offset. A machine
publishes at most 64 ports, SSH and its groups included.

Inside the workspace a machine answers at `<workspace>-<name>` (SSH and its
`tcp` and `udp` ports) and at `<workspace>-<name>-host`, the machine itself on
every port, TCP and UDP, for the resources `reachable_from` lets in; an
`internal` port also answers at `<workspace>-<name>-internal:<port>`. The
workspace's name is the [`livellm_workspace`](../data-sources/workspace.md)
data source's:

```terraform
data "livellm_workspace" "this" {}

resource "livellm_vm" "db" {
  name = "db-box"
  # …credentials…

  reachable_from = [livellm_container_app.api.name]
}

resource "livellm_container_app" "api" {
  name  = "api"
  image = "ghcr.io/acme/api:1.4"
  env = {
    DB_HOST = "${data.livellm_workspace.this.name}-db-box-host"
  }
}
```

Those names are the machine's: the platform refuses another resource named
`<machine>-host`, `<machine>-http`, `<machine>-internal` or `<machine>-rdp`
next to it.

### Public address

`public` turns the machine's public address on or off: SSH, its `tcp`/`udp`
ports and its port groups answer from outside, for `allow_cidrs`. Changed in
place.

```terraform
resource "livellm_vm" "build" {
  name = "build"
  # …credentials…

  public      = false
  allow_cidrs = ["203.0.113.0/24"] # kept while off
}

output "address" { value = livellm_vm.build.public_address }
```

- Left out of a create: the workspace's default. Left out later: the machine
  keeps what it has.
- Remote Desktop on a desktop (`windows`, `ubuntu-desktop`): published only
  when `public = true` is written at create or turned on from `false`. A
  desktop that reads `true` by default (created with `public` left out, or
  made before the switch) keeps Remote Desktop unpublished: writing
  `public = true` then changes nothing; `false`, apply, then `true` publishes
  it.
- `false` fails at apply where the workspace has no public switch
  (`public_switch_off`).
- Turning it on with `allow_cidrs` left out and none on the machine opens it
  to `0.0.0.0/0`; `allow_cidrs = []` with a turn-on is refused at plan time.
  Turning it off keeps the list.
- Turning it on again gives shifted port groups new offsets, and `ssh` a new
  port on a shared address; a mirrored group whose numbers were taken
  meanwhile fails at apply (`public_ports_taken`).
- Where the cluster gives each machine an address of its own,
  `public_address` holds it; none free fails at apply
  (`public_address_none_left`, `public_address_cap`).

### Private addresses

Where the platform offers private addresses, every new machine gets one
(Windows only where the platform says so): a fixed address of its own
(`172.16.0.12`) on a second network card (`enp2s0` on Linux), in a network
only the workspace's machines share. It never
changes, through restarts and moves, until the machine is deleted. Machines
of the workspace reach each other at their private addresses on any port, as
`reachable_from` allows; the first card stays as it is (the internet, SSH,
published ports, names inside the workspace). Choose the address when the
machine is made, or make the machine without one:

```terraform
data "livellm_workspace" "this" {}

resource "livellm_vm" "vpn" {
  name = "vpn"
  # …credentials…

  private_address = "172.16.0.20" # left out: the next free one
}

resource "livellm_vm" "worker" {
  name = "worker"
  # …credentials…

  reachable_from = [livellm_vm.vpn.name]
}

resource "livellm_vm" "scratch" {
  name = "scratch"
  # …credentials…

  private_network = false # one network card, no private address
}

output "range" { value = data.livellm_workspace.this.private_network.range }
output "worker" { value = livellm_vm.worker.private_address }
```

`private_address` is inside the workspace's range (the
[`livellm_workspace`](../data-sources/workspace.md) data source's
`private_network`), not one of its first ten addresses nor its last, and not
another machine's. `private_mac` is the private card's MAC, for Windows and
setups by hand.

Both are set when the machine is made and fixed for its life. Another
`private_network` or `private_address` on an existing machine is an error at
plan time, never a replacement; leaving them out keeps the machine as it is.
To make the machine anew, taint it first (`tofu taint` or `terraform taint`)
or rename it: `-replace` alone is refused while they differ. A deleted
machine's address is free again within a minute or so (until then the apply
says it is still being freed).

What the platform refuses is said at apply in its words: an address outside
the range, one of the network's own, another machine's, a range with no free
address left, and a private address where the platform offers none.

## Schema

### Required

- `name` (String) Workload id. Changing it replaces the VM.
- `username` (String) The login's username, for SSH too; on Windows it is an administrator (not `Administrator`, which is Windows' own). Changing it replaces the VM.
- `password_wo` (String, Sensitive, Write-only) The login's password, at least 8 characters — not stored in state.
- `password_wo_version` (Number) Rotation trigger for `password_wo`.

### Optional

- `os` (String) The system: `ubuntu` (24.04), `debian` (13), `fedora` (44) or `windows`. Debian and Fedora are servers only. Replaces the VM when changed. Defaults to `ubuntu`.
- `windows_edition` (String) With `os = "windows"`: `desktop` (Windows 11 Pro, the default) or `server` (Windows Server 2025, Server Core). Replaces the VM when changed.
- `desktop` (Boolean) An Ubuntu desktop instead of a terminal VM (not with `os = "windows"`). Replaces the VM when changed. Defaults to `false`.
- `cpus` (Number) How many cores (a core is one host thread). Left out, the platform's default for the kind of machine is read back (no plan to change it); removing it later keeps the size the machine has.
- `memory_gi` (Number) Memory in GiB. Left out, the platform's default for the kind of machine is read back (no plan to change it); removing it later keeps the size the machine has.
- `disk_gi` (Number) Root disk in GiB. Windows needs at least 64 (and gets 64 when this is left out). Left out, the platform's default for the kind of machine is read back (no plan to change it); removing it later keeps the size the machine has.
- `dedicated_cores` (Boolean) Whole cores of its server for this machine alone, instead of shared (the default). On servers whose cores have 2 threads, dedicated cores come in pairs (`cpus` = 2, 4, 6…), and the platform refuses another count at apply. On servers whose cores run at different clock speeds, they are all of one speed. A dedicated core counts as 2 of the plan's cores. Left out, the machine keeps what it has (`false` on a new machine); `false` makes them shared. A change reaches a running machine at its next restart. See [the example](#example-usage) for the refusals.
- `core_speed` (Number) With `dedicated_cores`, where the servers' cores run at different clock speeds: the clock in MHz of the cores to get (`5700` for 5.7 GHz), one of the servers' speeds (the [`livellm_machine_cores`](../data-sources/machine_cores.md) data source lists them). `0` (the default): any cores of one speed. Left out, the machine keeps what it has. A speed above `0` is refused at plan time on shared cores.
- `mixed_speeds` (Boolean) With `dedicated_cores`: keep this many cores although no single clock speed has that many free, so they may run at different speeds (the console's Continue with mixed speeds). Left out, the machine keeps what it has (`false` on a new machine); `false` asks for cores of one speed again. Refused at plan time on shared cores.
- `devices` (List of String, at most 8) The cluster's USB devices this machine has, by id: a controller or one device (the [`livellm_machine_devices`](../data-sources/machine_devices.md) data source lists them). Each is passed through to the machine, which then stays on the server that has it; a device is one machine's at a time. A change reaches a running machine at its next restart. Left out, the machine keeps what it has (none on a new machine); `[]` removes them. A GPU is never a device: it is `gpu`.
- `gpu` (String) A GPU rental of the workspace this machine uses: [`livellm_gpu_rental`](gpu_rental.md)'s `id` (`g-…`), one for machines (`use = "machine"`). The machine then runs on that GPU's server; one machine runs on a rental at a time, and a start waits until every GPU of it is ready. A change reaches a running machine at its next restart. Left out, the machine keeps what it has (none on a new machine); `""` takes the GPU off. The platform refuses a rental for apps, an unknown one, or a placement that names another server or region, in its own words.
- `time_zone` (String) The machine's time zone when it is made, an IANA name such as `Europe/Moscow`. Left out: the cluster's zone, else UTC. After that the zone is the machine's own to change on the machine itself: another value on an existing machine is refused at plan time.
- `port_groups` (List of Object, at most 8) Ports published together on the server's address (the host in `ssh`); see [the example](#example-usage). Left out, the machine keeps the groups it has (none on a new machine); `[]` removes them.
  - `name` (String, Required in a group) Lowercase letters, digits and hyphens, at most 15, unique on the machine.
  - `mirrored` (Boolean) Published at the same numbers as inside. Allocation: Dynamic (`count`; the platform picks the numbers) or Static (`ports`; the exact numbers). `count` and `ports` together are refused at plan time. Defaults to `false`.
  - `count` (Number) A Dynamic group's size, `1`..`64`. A Static group's reads back as the number of its ports.
  - `tcp`, `udp` (Boolean) A mirrored group's protocols, for all its ports (neither: TCP).
  - `allow_cidrs` (List of String) Who may connect; left out or empty: any address.
  - `ports` (List of Object, at most 64) The group's numbers inside the machine, each once, each `port` (Number, Required in a port) with `tcp` and `udp` (Boolean; neither: TCP). A Static group's exact numbers, with no `tcp` or `udp` on a port (its ports take the group's); a Dynamic group's are the platform's: read them here. Kept in the order written.
  - `offset` (Number, Read-only) Each port is published at its number plus `offset`, which the platform picks when the group is first saved and keeps for its life (`0` for a mirrored group).
- `ssh_keys` (List of String) SSH public keys for this machine alone, one `.pub` line each. They are installed for `username` next to the workspace's own keys (set on the console's Keys page), and a change reaches a running machine within a minute or two. On Windows they open SSH, with PowerShell as its shell. Leave it out to keep whatever the machine has. The platform keeps a machine's last keys, so replace a key rather than emptying the list — an empty list is refused at plan time.
- `stopped` (Boolean) Halt the VM without destroying it — the disk is kept and billing drops to disk-only.
- `stop_after` (String) Have the platform stop this machine after a while: a length of time such as `4h`, `90m` or `2h30m` (a minute to 30 days). See the example above for when the clock starts. Remove it to clear the stop time.
- `public` (Boolean) Public address: SSH, the `tcp`/`udp` ports and the port groups answer from outside, for `allow_cidrs`; on a desktop, Remote Desktop too, only when `true` is written at create or turned on from `false`. Left out of a create: the workspace's default; left out later: kept. Changed in place. See [Public address](#public-address).
- `allow_cidrs` (List of String) Source addresses (CIDRs) outside the workspace allowed to reach SSH and raw ports while `public` is on: `[]` for none, `0.0.0.0/0` for anyone. Left out, the machine keeps what it has (none on a new machine); a turn-on with it left out and none on the machine stores `0.0.0.0/0`; `[]` with a turn-on, or where `public` may turn on at apply (not known until apply, or a state that never read it), is refused at plan time. Who reaches the machine from inside the workspace is `reachable_from`.
- `reachable_from` (List of String) Which other resources of the workspace may connect to this one: their names, or `["*"]` for the whole workspace, also resources made later (`"*"` goes alone). Left out when creating: none. Removing it later keeps the value the resource has; `[]` closes it. A replacement is a new resource: it starts from this attribute, and other resources lose its name (see [Replacing a resource](../index.md#replacing-a-resource)). Through a key, letting more in needs the **Network** permission, except between resources the key made itself or when this resource already lets the whole workspace in; setting `["*"]` always needs it (see [Inside the workspace](../index.md#inside-the-workspace)). `allow_cidrs` and public ports open nothing inside the workspace.
- `private_network` (Boolean) Whether the machine has a private address: a fixed address of its own on a second network card (`enp2s0` on Linux), in a network only the workspace's machines share. Set when the machine is made: left out, it gets one wherever the platform offers private addresses (to Windows only where it says so); `false` makes it with one card. Fixed afterwards: another value on an existing machine is refused at plan time. See [Private addresses](#private-addresses).
- `private_address` (String) The machine's private address, such as `172.16.0.12`. Asked for when the machine is made (left out: the next free one in the workspace's range), then fixed for the machine's life: another value on an existing machine is refused at plan time. Refused at plan time with `private_network = false`, or when it isn't one IPv4 address. Null on a machine without one.
- `placement_strategy` (String) Where it runs: omit for automatic (the default; LiveLLM picks the host), `region` for any host in `placement_region`, `host` to pin `placement_host`. Changing it restarts the resource where it now belongs. A resource pinned to a host waits for that host while it is down.
- `placement_region` (String) Region to run in (`placement_strategy = "region"`).
- `placement_host` (String) Host id to pin to (`placement_strategy = "host"`); ids come from the [`livellm_hosts`](../data-sources/hosts.md) data source.
- `timeouts` (Block) `create` (default 15m, 45m for Windows) / `delete` (default 10m).
- `backup` (Block) Scheduled backups of the disk. Without the block none are scheduled; backups taken by hand are kept either way. A backup restores in place, with the machine stopped.
  - `schedule` (String, Required in the block) `@hourly`, `@daily`, `@weekly`, `@monthly` or a 5-field cron expression (UTC).
  - `keep` (Number, Required in the block) How many scheduled backups are kept, `1`..`100` — a count, unlike a database's `keep_days`.
- `database` (Block List, at most 8) A database or object storage of the workspace this machine may reach. Reach only: nothing is put into the machine (no variables) and nothing restarts. A database is reached only by what links it, and it can't be deleted while a machine links it. Through an API key the link needs the **Network** permission unless the key made both this machine and the database. Links are read back on every refresh, and an apply warns when the platform didn't keep them.
  - `name` (String, Required) The database's name, e.g. `livellm_storage.db.name`.
- `port` (Block List) Exposed ports:
  - `name` (String, Required) Port name — part of the hostname for HTTP ports.
  - `port` (Number, Required) Listener port inside the VM.
  - `tcp` (Boolean) Expose as a raw TCP address instead of HTTPS.
  - `udp` (Boolean) Expose as a raw UDP address.
  - `internal` (Boolean) No public address and no node port: the port is only an address inside the workspace, `<workspace>-<name>-internal:<port>` (and, as every port of the machine, `<workspace>-<name>-host:<port>`), for the resources `reachable_from` lets in.

### Read-Only

- `ready` (Boolean) Whether the VM is up.
- `expires_at` (String) When the platform will stop the machine (RFC 3339). Empty when it has no stop time.
- `ssh` (String) `host:port` to SSH into the VM.
- `url` (String) The first exposed HTTP port's public HTTPS URL.
- `endpoints` (List of Object) Every exposed port (`name`, `url`, `addr`, `tcp`, `udp`).
- `running_core_speed` (Number) Dedicated cores only: the clock in MHz of the cores the running machine got, when they are all of one speed. Null on shared cores (they have no clock), while it isn't running, when they run at different speeds, and where the servers list no speeds.
- `running_mixed_speeds` (Boolean) Dedicated cores only: `true` when the running machine's cores run at different clock speeds (the console's "Mixed core speeds"), `false` when they are all of one speed. Null on shared cores (they have no clock), while it isn't running and where the servers list no speeds.
- `running_cpu_model` (String) The CPU model of the server the running machine runs on, shared or dedicated cores (`"Intel Core i9-14900K"`). Null while it isn't running, and from a platform that doesn't say.
- `public_address` (String) The machine's own public address, where the cluster gives each machine one. Null on a shared address (the host in `ssh`) and while `public` is `false`.
- `private_mac` (String) The MAC of the machine's private card, for Windows and setups by hand. Null on a machine without a private address.

## Import

```shell
terraform import livellm_vm.dev dev-box
```

Import reads the machine's sizes, cores, devices, time zone, port groups,
private address and public address.

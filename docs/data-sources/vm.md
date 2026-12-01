---
page_title: "livellm_vm Data Source - livellm"
description: |-
  Live state of one VM: readiness, SSH address and the real URL of every
  exposed port.
---

# livellm_vm (Data Source)

Reads one VM's live state from the platform: whether it's up, its SSH
address, and the public URL of every exposed port. This is the supported way
to reference a VM's addresses in outputs and other resources — the platform
reports the real URLs, so never build hostnames by hand.

## Example Usage

```terraform
data "livellm_vm" "dev" {
  id = "vm-1"
}

output "dev_ssh" {
  value = data.livellm_vm.dev.ssh # e.g. "203.0.113.7:32148"
}

# The first exposed HTTP port's public HTTPS URL:
output "dev_url" {
  value = data.livellm_vm.dev.url
}

# Or a specific port by name:
output "api_url" {
  value = one([for e in data.livellm_vm.dev.endpoints : e.url if e.name == "api"])
}
```

## Schema

### Required

- `id` (String) The VM's workload id.

### Read-Only

- `type` (String) Workload type: `vm-ubuntu`, `vm-ubuntu-desktop` or `vm-windows`.
- `ready` (Boolean) Whether the VM is up and reachable.
- `phase` (String) Lifecycle phase (`Pending`, `Running`, …).
- `ssh` (String) `host:port` to SSH into the VM. Empty until assigned.
- `url` (String) The first exposed HTTP port's public HTTPS URL. Empty when no HTTP port is exposed.
- `running_core_speed` (Number) Dedicated cores only: the clock in MHz of the cores the running VM got, when they are all of one speed. Null on shared cores (they have no clock), while it isn't running, when they run at different speeds, and where the servers list no speeds.
- `running_mixed_speeds` (Boolean) Dedicated cores only: `true` when the running VM's cores run at different clock speeds, `false` when they are all of one speed. Null on shared cores, while it isn't running and where the servers list no speeds.
- `running_cpu_model` (String) The CPU model of the server the running VM runs on, shared or dedicated cores (`"Intel Core i9-14900K"`). Null while it isn't running, and from a platform that doesn't say.
- `private_network` (Boolean) Whether the VM has a private address: a fixed address of its own on a second network card, in a network only the workspace's machines share.
- `private_address` (String) The VM's private address, such as `172.16.0.12`. Null on a VM without one.
- `private_mac` (String) The MAC of the VM's private card, for Windows and setups by hand. Null on a VM without a private address.
- `public` (Boolean) Whether the VM has a public address: SSH, its tcp/udp ports and its port groups answer from outside, for its allow list. `true` on a platform without the public switch (API below 0.97).
- `public_address` (String) The VM's own public address, where the cluster gives each machine one. Null on a shared address (the host in `ssh`) and while `public` is `false`.
- `endpoints` (List of Object) Every exposed port:
  - `name` (String) Port name.
  - `url` (String) Public HTTPS URL — HTTP ports.
  - `addr` (String) `host:port` — raw TCP/UDP ports.
  - `tcp` (Boolean) True for a raw TCP port.
  - `udp` (Boolean) True for a raw UDP port.

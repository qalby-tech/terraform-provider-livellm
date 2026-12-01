---
page_title: "livellm_vms Data Source - livellm"
description: |-
  Every VM in the workspace with its live state.
---

# livellm_vms (Data Source)

Lists every VM in the workspace with its live state — for building maps of
ids to URLs, feeding `for_each`, or asserting fleet health, without
hardcoding ids.

## Example Usage

```terraform
data "livellm_vms" "all" {}

output "vm_urls" {
  value = { for vm in data.livellm_vms.all.vms : vm.id => vm.url }
}

output "all_ready" {
  value = alltrue([for vm in data.livellm_vms.all.vms : vm.ready])
}

output "private_addresses" {
  value = { for vm in data.livellm_vms.all.vms : vm.id => vm.private_address if vm.private_network }
}

output "public_addresses" {
  value = { for vm in data.livellm_vms.all.vms : vm.id => vm.public_address if vm.public_address != null }
}
```

## Schema

### Read-Only

- `vms` (List of Object) One entry per VM:
  - `id` (String) Workload id.
  - `type` (String) `vm-ubuntu`, `vm-ubuntu-desktop` or `vm-windows`.
  - `ready` (Boolean) Whether the VM is up.
  - `phase` (String) Lifecycle phase.
  - `ssh` (String) `host:port` for SSH. Empty until assigned.
  - `url` (String) First exposed HTTP port's URL, if any.
  - `running_core_speed` (Number) Dedicated cores only: clock in MHz of the running VM's cores, when they are all of one speed; else null (always on shared cores, which have no clock).
  - `running_mixed_speeds` (Boolean) Dedicated cores only: `true` when the running VM's cores run at different clock speeds; null on shared cores, when it isn't running or the servers list no speeds.
  - `running_cpu_model` (String) The CPU model of the server the running VM runs on, shared or dedicated cores; null while it isn't running.
  - `private_network` (Boolean) Whether the VM has a private address.
  - `private_address` (String) The VM's private address, such as `172.16.0.12`; null on a VM without one.
  - `private_mac` (String) The MAC of the VM's private card; null on a VM without a private address.
  - `public` (Boolean) Whether the VM has a public address; `true` on a platform without the public switch (API below 0.97).
  - `public_address` (String) The VM's own public address; null on a shared address and while `public` is `false`.
  - `endpoints` (List of Object) Every exposed port (`name`, `url`, `addr`, `tcp`, `udp`).

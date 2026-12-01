---
page_title: "livellm_node_ports Data Source - livellm"
description: |-
  The port range for a machine's port groups and the numbers in it this workspace holds.
---

# livellm_node_ports (Data Source)

Reads the cluster's port range, where a Static mirrored port group's numbers
must be (see [`livellm_vm`](../resources/vm.md)'s `port_groups`), and the
numbers in it this workspace already holds. Numbers other workspaces hold are
never listed; naming one is refused at apply (`group_ports_taken`).

## Example Usage

```terraform
data "livellm_node_ports" "this" {}

locals {
  held = toset([for u in data.livellm_node_ports.this.in_use : u.port])
}

output "range" {
  value = "${data.livellm_node_ports.this.from}-${data.livellm_node_ports.this.to}"
}
```

## Schema

### Read-Only

- `from` (Number) The range's first number.
- `to` (Number) The range's last number.
- `in_use` (List of Object) The numbers this workspace holds:
  - `port` (Number) The number.
  - `resource` (String) The resource that holds it; null when unknown.
  - `group` (String) The port group that holds it; null for none.

Needs LiveLLM API 0.103.7 or newer: on an older one the read fails ("Cannot
read the node ports").

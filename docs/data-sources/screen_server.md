---
page_title: "livellm_screen_server Data Source - livellm"
description: |-
  A Windows machine's screen server: working, installing, failed or none.
---

# livellm_screen_server (Data Source)

Reads a Windows machine's screen server, which shows the console a desktop
drawn on a GPU. Every Windows machine made on LiveLLM API 0.103.7 or newer has
it. Nothing here installs it: a machine made before gets it from the console
or with the CLI. Nothing restarts the machine.

## Example Usage

```terraform
data "livellm_screen_server" "win" {
  vm = livellm_vm.win.id
}

output "screen_server" {
  value = "${data.livellm_screen_server.win.state} ${data.livellm_screen_server.win.detail}"
}
```

The read asks the running machine, so it is made at each plan: a machine
being created in the same plan is read after it exists.

## Schema

### Required

- `vm` (String) The machine's id (`livellm_vm`'s `id`).

### Read-Only

- `state` (String) `working`, `installing`, `failed` (`detail` says why),
  `none` (a machine made before it), `unsupported` (not a Windows machine);
  or `machine-stopped` and `machine-unreachable` when the machine can't be
  read now, so a plan never fails for a stopped machine (`detail` says why).
- `detail` (String) What is set up, or why it failed. Empty when there is
  none.
- `log` (List of String) The last lines of the screen server program's log in
  the machine.

Needs LiveLLM API 0.103.7 or newer: on an older one the read fails ("Cannot
read the screen server").

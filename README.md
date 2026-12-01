# Terraform Provider for LiveLLM Cloud

Manage your [LiveLLM Cloud](https://cloud.live-llm.com) workspace as code —
reviewable, versioned, repeatable — with Terraform or OpenTofu. The provider
drives the same public API as the dashboard.

- Registry: [`qalby-tech/livellm`](https://registry.terraform.io/providers/qalby-tech/livellm)
- Provider documentation: [docs](docs/) (rendered on the Terraform Registry)
- Platform guide: [Terraform on LiveLLM Cloud](https://docs.live-llm.com/terraform)

## Requirements

- [Terraform](https://developer.hashicorp.com/terraform/downloads) ≥ 1.0
  (protocol 6) or [OpenTofu](https://opentofu.org)
- A LiveLLM Cloud workspace API key (`llc_…`) — mint one on your workspace's
  [API keys page](https://cloud.live-llm.com/api-keys)

## Quick start

```hcl
terraform {
  required_providers {
    livellm = {
      source = "qalby-tech/livellm"
    }
  }
}

provider "livellm" {}

data "livellm_workspace" "this" {}

output "workspace" {
  value = data.livellm_workspace.this.name
}
```

```sh
export LIVELLM_API_KEY="llc_…"
terraform init
terraform plan
```

> **OpenTofu:** use the fully-qualified source
> `registry.terraform.io/qalby-tech/livellm` until the provider is listed in
> the OpenTofu registry — everything else works identically.

## Authentication

Authenticate with a workspace API key — each key manages the workspace it
was minted in. Set it via the `LIVELLM_API_KEY` environment variable
(recommended) or the provider's `api_key` attribute.

## Status

Manage the core of a workspace as code today:

| Resource | What it creates |
|---|---|
| `livellm_vm` | A machine: Ubuntu (terminal or desktop), Debian, Fedora or Windows; SSH keys, ports, port groups, a stop time, the databases it reaches, dedicated cores, devices (a GPU, a USB controller), a private address, a public address |
| `livellm_container_app` | An app from an image or a Git repo the platform builds — one service of a Composable App (`stack`, `hostname`, `starts_after`), linked to its databases (`database`), HTTP, raw TCP/UDP and internal ports, volumes, stop and start |
| `livellm_storage` | Managed Postgres, Redis or object storage (S3), backups, admin console, external access |
| `livellm_browser` | A browser with a live view: Chrome (CDP) or Camoufox (Playwright); locale, time zone and rotating proxies |
| `livellm_browser_api` | One address that drives several browsers, Chrome and Camoufox together: fewest open tabs, sessions, or a named browser |
| `livellm_desktop_app` | A Linux desktop in a container that starts in seconds, one for each agent or task |
| `livellm_alert_settings` | Which alerts one resource gets (down, CPU, memory, disk, GPU) and at what level |
| `livellm_gpu_rental` | A GPU, or a cluster of GPUs on one server, rented by the hour or booked for later, for a machine or shared by apps |

Data sources: `livellm_workspace`, `livellm_vm`, `livellm_vms`, `livellm_hosts`,
`livellm_machine_cores`, `livellm_machine_devices`, `livellm_gpu_models`, `livellm_gpus`,
`livellm_gpu_driver`, `livellm_screen_server`, `livellm_node_ports`.

Every resource can say where it runs (`placement_strategy`, `placement_region`,
`placement_host`): left out, LiveLLM picks the host; a region runs it on any of
that region's hosts; a host pins it. `livellm_hosts` lists the hosts and
regions.

Resources can't reach each other inside the workspace unless you say so:
every resource but a database has `reachable_from` (names, `["*"]` for the
whole workspace, `[]` or left out for none), `starts_after` lets an app reach
what it names, and a database is reached only by what links it (a `database`
block on an app, a machine or a Desktop App; without variables it is reach
only). Letting more in through a key needs the Network permission, except
between resources the key made itself or when the one reached already lets
the whole workspace in ([docs](docs/index.md#inside-the-workspace)).

Creates and updates wait until the resource is actually serving, and plan-pool
exhaustion surfaces as a clear diagnostic rather than a raw HTTP error: turn on
pay as you go or raise the plan on the console's Billing page, or on an
organization's workspace ask an owner of the organization to give it more under
Organization → Billing. Pay as you go past its monthly limit, a card missing, a
payment overdue and pay as you go not yet open to the account each get their
own diagnostic, naming what a person does on the Billing page (an API key can't
add a card, pay or raise the limit). A dedicated core (`dedicated_cores = true`)
counts as 2 of the plan's cores, and as 2 on pay as you go; a shared core
counts as 1. Create/update timeouts are configurable per resource via the standard `timeouts` block.

~> Write-only arguments (`password_wo`) require Terraform 1.11+ or
OpenTofu 1.11+.

## Examples

- [`examples/basic`](examples/basic) — provider setup plus the
  `livellm_workspace` data source. Full per-resource examples live in the
  [registry documentation](https://registry.terraform.io/providers/qalby-tech/livellm/latest/docs).
- [`examples/dedicated-machine`](examples/dedicated-machine) — the servers'
  core speeds, a machine with dedicated cores, the clock of the cores it got
  and the CPU model of its server; applying it creates the machine.

## Developing the provider

```sh
go build ./...

# Point Terraform at your local build (skips the registry):
cat > ~/.terraformrc <<EOF
provider_installation {
  dev_overrides {
    "qalby-tech/livellm" = "$(pwd)"
  }
  direct {}
}
EOF
go build -o terraform-provider-livellm && cd examples/basic && terraform plan
```

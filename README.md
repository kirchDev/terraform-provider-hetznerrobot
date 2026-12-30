<div align="center">

# 🖥️ terraform-provider-hetznerrobot

**Manage Hetzner Robot as code — dedicated servers, IPs, failover, rDNS, firewalls, vSwitches, Storage Boxes and orders, reconciled by OpenTofu**

[![Release](https://img.shields.io/github/v/release/kirchDev/terraform-provider-hetznerrobot?style=flat-square&label=release&color=1E88E5)](https://github.com/kirchDev/terraform-provider-hetznerrobot/releases/latest)
[![OpenTofu Registry](https://img.shields.io/badge/opentofu-kirchdev%2Fhetznerrobot-FFDA18?style=flat-square&logo=opentofu&logoColor=black)](https://search.opentofu.org/provider/kirchdev/hetznerrobot/latest)
[![Terraform Registry](https://img.shields.io/badge/terraform-kirchdev%2Fhetznerrobot-7b42bc?style=flat-square&logo=terraform&logoColor=white)](https://registry.terraform.io/providers/kirchDev/hetznerrobot/latest)
[![Tests](https://img.shields.io/github/actions/workflow/status/kirchDev/terraform-provider-hetznerrobot/ci.yml?branch=main&style=flat-square&label=tests)](https://github.com/kirchDev/terraform-provider-hetznerrobot/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/github/license/kirchDev/terraform-provider-hetznerrobot?style=flat-square&color=1E88E5)](LICENSE)

</div>

---

```hcl
resource "hetznerrobot_failover" "vip" {
  ip               = "88.99.1.10"
  active_server_ip = data.hetznerrobot_server.standby.server_ip
}
```

Your dedicated servers declared in HCL and reconciled by OpenTofu — not clicked together in Robot. Covers the complete [Robot webservice](https://robot.hetzner.com/doc/webservice/en.html); the Hetzner Cloud side stays with the official [`hcloud`](https://search.opentofu.org/provider/hetznercloud/hcloud/latest) provider.

> [!IMPORTANT]
> **Pre-1.0.** Most of the provider is verified against the live webservice; what could not or should not be tried on the test account — reinstalls, cancellations, failover, Storage Boxes and **all ordering** — is built from the official documentation and covered by mock tests only. See [Test status](#-test-status). Pin an exact version.

> [!WARNING]
> **Traffic warnings end on 12 January 2027.** Hetzner will remove the four warning fields and the [IP](https://robot.hetzner.com/doc/webservice/en.html#post-ip-ip) and [subnet](https://robot.hetzner.com/doc/webservice/en.html#post-subnet-net-ip) write endpoints. Migrate to the read-only data sources before upgrading to the next breaking release. [See the migration steps below](#traffic-warnings).

## 📦 Install & run

This example pins [v0.2.0](https://github.com/kirchDev/terraform-provider-hetznerrobot/releases/tag/v0.2.0). If your state contains `hetznerrobot_ip` or `hetznerrobot_subnet` resources, [check the migration steps](#traffic-warnings) before running a plan. The constraint `~> 0.1` allows later 0.x releases that may no longer recognize those resources.

```hcl
terraform {
  required_providers {
    hetznerrobot = {
      source  = "kirchdev/hetznerrobot"
      version = "= 0.2.0"
    }
  }
}

provider "hetznerrobot" {} # HETZNER_ROBOT_USER / HETZNER_ROBOT_PASSWORD

data "hetznerrobot_server" "web" {
  server_number = 321
}

resource "hetznerrobot_rdns" "web" {
  ip  = data.hetznerrobot_server.web.server_ip
  ptr = "web1.example.com"
}

resource "hetznerrobot_firewall" "web" {
  server_number = data.hetznerrobot_server.web.server_number
  input_rules = [
    { name = "ssh", ip_version = "ipv4", dst_port = "22", protocol = "tcp", action = "accept" },
    { name = "https", ip_version = "ipv4", dst_port = "443", protocol = "tcp", action = "accept" },
  ]
}
```

```bash
export HETZNER_ROBOT_USER="..."      # Robot → Settings → Web service and app settings
export HETZNER_ROBOT_PASSWORD="..."
tofu plan
```

> [!WARNING]
> Robot blocks the calling IP for **ten minutes after three failed logins**. Check the credentials before a plan loops over them.

## ✨ Features

- **🖥️ Complete webservice** — every documented endpoint is a resource or a data source, or deliberately left out (see below).
- **🛡️ Safe with money and machines** — orders save their state the moment Robot accepts them and never re-order on a timeout; destroying an order, a server or a Storage Box only forgets it — cancelling is its own resource.
- **🔁 One-shot actions as resources** — resets and Wake on LAN run on create and again whenever their `triggers` change; boot configurations survive the reboot that consumes them without planning a re-activation.
- **🧭 Import everything** — by the natural key (`server_number`, IP, fingerprint, `<storagebox_id>/<name>`, transaction id).
- **🎯 Only real changes** — Optional + Computed settings keep their live value when left out of the configuration.
- **⏱️ Honours the limits** — Storage Box writes keep Robot's 5-second spacing. Failed logins and non-idempotent writes are never retried.
- **Collection reads** — outside Storage Boxes, the provider treats `404 NOT_FOUND` as an empty list. `GET /server` also accepts `404 SERVER_NOT_FOUND`. For `GET /storagebox`, a 404 means an empty list only with `STORAGEBOX_NOT_FOUND`. Empty snapshot and sub-account lists require `200 []`.
- **🚀 OpenTofu & Terraform** — published as `kirchdev/hetznerrobot` on both registries.

## 🗺️ Coverage

[28 resources](docs/resources/) and [40 data sources](docs/data-sources/) cover 98 of the 105 method and path combinations in the [Robot webservice reference](https://robot.hetzner.com/doc/webservice/en.html) as of 29 December 2026. The seven exclusions are listed below.

<details>
<summary>Resources & data sources</summary>

- **Servers** — `hetznerrobot_server` (adopt + rename), `hetznerrobot_server_cancellation`; data sources `hetznerrobot_server(s)`, `hetznerrobot_server_cancellation`.
- **IPs & subnets** — `hetznerrobot_ip`, `hetznerrobot_subnet` (traffic warnings — deprecated, Hetzner removes them on 2027-01-12), `hetznerrobot_ip_mac`, `hetznerrobot_subnet_mac`, `hetznerrobot_ip_cancellation`, `hetznerrobot_subnet_cancellation`; data sources `hetznerrobot_ip(s)`, `hetznerrobot_subnet(s)`, `hetznerrobot_ip_mac`, `hetznerrobot_subnet_mac`, `…_ip_cancellation`, `…_subnet_cancellation`.
- **Failover & rDNS** — `hetznerrobot_failover`, `hetznerrobot_rdns`; data sources `hetznerrobot_failover(s)`, `hetznerrobot_rdns`, `hetznerrobot_rdns_entries`.
- **Access & boot** — `hetznerrobot_ssh_key`, `hetznerrobot_boot_rescue`, `…_boot_linux`, `…_boot_vnc`, `…_boot_windows`, `hetznerrobot_server_reset`, `hetznerrobot_wake_on_lan`; data sources `hetznerrobot_ssh_key(s)`, `hetznerrobot_boot`, `hetznerrobot_reset(s)`.
- **Firewall** — `hetznerrobot_firewall`, `hetznerrobot_firewall_template`; data sources `hetznerrobot_firewall`, `hetznerrobot_firewall_template(s)`.
- **vSwitch** — `hetznerrobot_vswitch` and `hetznerrobot_vswitch_server`; data sources `hetznerrobot_vswitch(es)`.
- **Storage Box** (deprecated Robot API for the inclusive BX10) — `hetznerrobot_storagebox`, `…_storagebox_snapshot`, `…_storagebox_snapshot_plan`, `…_storagebox_subaccount`; data sources `hetznerrobot_storagebox(es)`, `…_storagebox_snapshots`, `…_storagebox_snapshot_plan`, `…_storagebox_subaccounts`.
- **Ordering** — `hetznerrobot_server_order`, `hetznerrobot_server_market_order`, `hetznerrobot_server_addon_order`; data sources of the same three names for individual transaction lookups, plus `hetznerrobot_server_product(s)`, `hetznerrobot_server_market_product(s)`, `hetznerrobot_server_addon_products`, `hetznerrobot_currency`.
- **Traffic** — data source `hetznerrobot_traffic`.

</details>

<details>
<summary>Deliberately left out</summary>

- **`GET /boot/{n}/rescue/last`, `GET /boot/{n}/linux/last`** — they only repeat the password of the last activation, which the boot resource already holds.
- **Order transaction listings** (`GET /order/*/transaction`) — Robot retains only 30 days of history. Each of the three order types supports direct lookup by `transaction_id`.
- **`POST /storagebox/{id}/snapshot/{name}` (revert)** — a destructive one-off that rolls a whole box back; do it consciously in Robot.
- **`GET /wol/{n}`** — only echoes the server's addresses; `hetznerrobot_server.wol` says whether Wake on LAN is available.
- **Domain registration** — not part of the webservice.

</details>

### Traffic warnings

**Before 12 January 2027**, save any thresholds you need while [Robot still reports the warning settings](https://robot.hetzner.com/doc/webservice/en.html#post-ip-ip). If all four fields are present, you can complete the steps below with `version = "= 0.2.0"`. Keep a newer compatible version pinned if you already use one.

**On or after 12 January 2027, or as soon as any field disappears**, v0.2.0 can overwrite saved settings with `false` or `null` during refresh and try to write them again. An upgrade cannot recover overwritten values. Before the next plan or apply, remove all four obsolete arguments and references. Pin the exact published version of the transition release whose [release notes](https://github.com/kirchDev/terraform-provider-hetznerrobot/releases) confirm that it retains missing values and still supports both resources. If it is not yet available in your registry, wait before refreshing state or applying.

1. While using a release that still knows the deprecated `hetznerrobot_ip` and `hetznerrobot_subnet` resources, replace references with the matching [IP](docs/data-sources/ip.md) or [subnet](docs/data-sources/subnet.md) data source. Remove dependencies on `traffic_warnings`, `traffic_hourly`, `traffic_daily` and `traffic_monthly`. The separate `hetznerrobot_traffic` usage query remains available.
2. Remove those two kinds of resource blocks, review the plan and apply. Their destroy operation only forgets the address. It never cancels an IP or subnet.
3. Check that neither resource remains in state. Only then relax the exact version pin. The [separate breaking change](https://github.com/kirchDev/terraform-provider-hetznerrobot/pull/21) can merge only after the transition release has shipped and no earlier than 12 January 2027. A provider without those resources cannot read their state.

In the full transition release, data sources and new imports return `null` for each absent field. Existing resources retain the last reported value with a warning so refresh cannot cause repeated writes. A change to an unavailable field fails before a write.

### Changing vSwitch membership management

An explicit [`servers` set](docs/resources/vswitch.md) owns every attachment. An empty set detaches **all** members. Omit the argument when using [individual memberships](docs/resources/vswitch_server.md). Do not mix the two, even with `ignore_changes = [servers]`. That setting can carry the full set from state into the plan even when you omit `servers`.

When updating an explicit set, the provider skips changes already reflected in Robot. If a join or removal conflicts with the plan, the vSwitch update stops before writing. This applies to both a direct `apply` and a saved plan. Review a new plan before retrying. It may now include detaching a server added elsewhere.

**Switch owners in two steps to avoid an interruption.** The provider serializes changes to a vSwitch within one client. Provider configurations, including aliases, use separate clients and do not share locks or detach confirmations. Coordinate changes across workspaces.

- **To individual memberships** — omit `servers` and apply. Then add the resource blocks and import each existing attachment as `<vswitch_id>/<server_number>` before the next apply.
- **Back to a complete set** — leave `servers` omitted and replace each individual resource block with a [`removed` block](https://opentofu.org/docs/language/resources/syntax/) like the one below. Check that the plan only forgets the bindings and apply. Once they are out of state, remove the `removed` blocks and set `servers` to the complete desired set. Review the plan before applying again.

```hcl
removed {
  from = hetznerrobot_vswitch_server.web
  lifecycle {
    destroy = false
  }
}
```

Deleting a membership block and setting `servers` in one apply can cause a conflict or leave a server disconnected until a second apply. Even a successful apply can skip the vSwitch update if the planned set looks unchanged.

For a CLI without `removed` support, use its `state rm` command on the individual bindings after backing up state, while `servers` is still omitted.

Robot permits 500 [detail reads](https://robot.hetzner.com/doc/webservice/en.html#get-vswitch-vswitch-id) per hour and 100 each for [attach](https://robot.hetzner.com/doc/webservice/en.html#post-vswitch-vswitch-id-server) and [detach](https://robot.hetzner.com/doc/webservice/en.html#delete-vswitch-vswitch-id-server). Every individual membership and the parent read the entire vSwitch on refresh. Preflight checks and polling add more calls. Prefer a single `servers` set for large groups when you own all attachments. If a join was accepted but readiness is uncertain, check Robot and refresh before relying on the connection or retrying. To block downstream actions until the connection is ready, use a [postcondition](https://opentofu.org/docs/language/expressions/custom-conditions/) on `self.status == "ready"`.

### Managing shared infrastructure

- **rDNS** — [`allow_overwrite = false`](docs/resources/rdns.md) uses Robot's create-only request. On `RDNS_ALREADY_EXISTS`, check the PTR and import it by IP to manage it. Existing configurations and imports default to `true`. Choosing `false` after import produces a one-time state update. Only changing `ptr` sends an update.
- **Separate MAC** — [`data.hetznerrobot_ip_mac`](docs/data-sources/ip_mac.md) distinguishes unsupported addresses (`available = false`) from eligible ones without an assignment (`available = true`, `mac = null`). The lookup never creates a MAC.
- **Storage Boxes** — keep the included 100 GB BX10 in Robot. Only migrate [standalone boxes](https://docs.hetzner.com/storage/storage-box/faq/faq/) after confirming the box and its managed children in Hetzner Console. Import supported objects into the appropriate provider and check the plan. Then forget the old Robot bindings without destroying the objects. A missing parent or a generic 404 proves neither migration nor deletion. For snapshots and sub-accounts, `200 []` means an empty list. A 404 is an error.
- **Order lookups** — the [standard](docs/data-sources/server_order.md), [auction](docs/data-sources/server_market_order.md) and [add-on](docs/data-sources/server_addon_order.md) data sources read an existing transaction once. They require ordering access and never submit an order. Switch to the delivered object's identifier before the 30-day lookup window expires.

## 🧪 Test status

Every resource and data source runs through acceptance tests against an in-memory mock of the webservice in CI — create, update, import and destroy, including the asynchronous parts (firewall and vSwitch "in process", order transactions) and the error paths (rate limit, 404 collections, conflicts).

| Area | Live-verified (October 2026) | Notes |
| :-- | :-: | :-- |
| `hetznerrobot_server`, `hetznerrobot_ip`, `hetznerrobot_subnet` | ✅ | adopt, rename / change traffic warnings, restore, import |
| `hetznerrobot_rdns`, `hetznerrobot_ssh_key`, `hetznerrobot_firewall_template`, `hetznerrobot_vswitch` | ✅ | create → update → import → destroy |
| `hetznerrobot_firewall` | ✅ | adopt without losing rules, replace rules, import; original configuration restored. Mail rule ownership is mock-tested only |
| `hetznerrobot_boot_rescue` + `hetznerrobot_server_reset` | ✅ | activate → hardware reset into the Rescue System → no re-activation planned once Robot clears it → reset back |
| `hetznerrobot_wake_on_lan` | ✅ | WoL packet |
| Data sources: servers, IPs, subnets, rDNS, SSH keys, resets, boot, firewall, firewall templates, vSwitches, failovers, Storage Boxes, traffic, server / IP cancellation info | ✅ | read, including Robot's empty-collection answers |
| Individual vSwitch memberships, create-only rDNS, MAC and transaction lookups, boot key fingerprints, cancellation response variants, partial traffic removal and Storage Box migration | ❌ **mock only** | protocol, HTTP and lifecycle regressions covered without a live account |
| `hetznerrobot_boot_linux`, `…_vnc`, `…_windows`, all `*_cancellation` resources | ❌ **untested** | reinstall or cancel — deliberately never run live |
| `hetznerrobot_failover`, `hetznerrobot_ip_mac`, `hetznerrobot_subnet_mac`, Storage Box resources | ❌ **untested** | the test account has no failover IP, no MAC-capable address and no Storage Box |
| `hetznerrobot_server_order`, `…_server_market_order`, `…_server_addon_order`, product data sources, `hetznerrobot_currency` | ❌ **untested** | ordering is deliberately not enabled for the test account |

> [!CAUTION]
> **Ordering has never been run against the live API — `test = true` included.** That Robot validates a `test = true` order without processing it is what the documentation says, not something this provider has observed. Before relying on it, send one test order by hand (`curl … -d test=true`) and check in Robot that nothing was ordered. While ordering is disabled for the webservice user, every `/order/*` call — products and currency included — answers 401.

The untested parts follow the [official documentation](https://robot.hetzner.com/doc/webservice/en.html) and the behaviour of the verified endpoints. The live suite only creates throwaway entities and restores every setting it changes; resets and firewall changes need an extra opt-in for an idle server, and it never reinstalls, cancels, reroutes or orders anything:

```bash
TF_ACC=1 HETZNER_ROBOT_LIVE=1 HETZNER_ROBOT_USER=… HETZNER_ROBOT_PASSWORD=… \
  HETZNER_ROBOT_LIVE_SERVER=<server number> HETZNER_ROBOT_LIVE_WRITE=1 HETZNER_ROBOT_LIVE_VSWITCH=1 \
  HETZNER_ROBOT_LIVE_DISRUPT=1 \
  go test ./internal/provider -run TestLive -v
```

Reports from runs against real accounts are very welcome.

## 📚 Documentation

Per-resource docs live under [`docs/`](docs/), generated from the schema with `make docs` (build + export schema + tfplugindocs).

## 🤝 Contributing

PRs welcome. Conventional Commits required (enforced via commitlint). Husky runs the linters/formatters on `git commit`.

> [!TIP]
> `make test` and `TF_ACC=1 go test ./...` (mock acceptance tests, needs `tofu` on PATH) run without an account.

See [CONTRIBUTING.md](CONTRIBUTING.md) for the full workflow.

## 🛣️ Versioning

[Semantic Versioning](https://semver.org/) via [bumpthis](https://github.com/kirchDev/bumpthis) — see [CHANGELOG.md](CHANGELOG.md).

## 📄 License

[MIT](LICENSE) © [Titus Kirch](https://github.com/TitusKirch/) / [IT-Dienstleistungen Titus Kirch](https://kirch.dev)

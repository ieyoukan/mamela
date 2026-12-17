# Mamela

Mamela is an experimental declarative infrastructure controller powered by [Emela](https://github.com/emela-lang/emela).

It aims to reconcile machines and Linux node configuration safely through a Go control plane and pull-based agents. Mamela itself knows no particular infrastructure: machines come from providers, untrusted WASM programs distributed as Pomes — Proxmox VE through [mamela-proxmox](https://github.com/ieyoukan/mamela-proxmox), AWS-style APIs as in [`examples/ec2`](examples/ec2). Each provider writes its own safety checks (guards), explicit operations (delete, reboot, adopt) and setup scripts, and Mamela enforces them ([ADR 0006](docs/adr/0006-proxmox-out-of-core.md)).

Early development — no production-ready implementation yet. Evaluation, planning and approvals, the operation journal, isolated providers, the pull-based mamelet, and mamelacd (which follows a repository of declarations on GitHub) are implemented. The development log records limited live infrastructure checks; these do not establish production readiness. See the [operator experience review](docs/reviews/2026-11-12-operator-experience.md) for current limitations.

## Run Mamela on its own

The `mamela` CLI evaluates declarations, plans, records approvals and applies changes locally. For managed Linux nodes, `mamela serve` provides registration, signed revisions and authenticated reports. Use a pull agent for continuous repair or choose SSH or Local for on-demand execution. [Standalone operation](docs/standalone.md) covers the [Control Plane declaration](examples/controlplane/src/main.emel) and enrollment. [mamelacd](docs/gitops.md) is an optional GitOps client with its own installation and state.

The [portable recipe](examples/portable) shares machine, root disk and network requests between Proxmox and the EC2 example. [Application grants](examples/access) have separate IAM and pool ACL providers. [ADR 0025](docs/adr/0025-execution-and-standalone-control-plane.md) specifies the contract for a future GCP implementation.

## Try the current implementation

Requires Go 1.27 on macOS arm64 or Linux x86_64 (the platforms Emela publishes binaries for).

```sh
# From a Mamela checkout:
scripts/install-toolchain.sh
go run ./cmd/mamela toolchain
go run ./cmd/mamela eval --twice examples/homelab
go run ./cmd/mamela caps examples/homelab
```

These commands need no provider credentials. The first installs the pinned tools and dependencies. The next three verify the tools, check that evaluating twice gives the same graph, and show the operations and permissions that the declaration can request. They make no infrastructure changes. Keep the example inside the checkout so its relative dependencies resolve.

If you received a mamelacd notification, [compare the saved plan with its baseline](docs/gitops.md#reading-alerts). Deployment, capability changes, and health are reported independently. For Codex or Claude, the [Mamela skill](.agents/skills/mamela-dev/SKILL.md) also covers first use and alert review.

A declaration is an Emela program whose `main` declares the desired state. A small one writes everything in `main`, and Emela infers the types, so there is nothing to annotate. This one declares an instance of the example EC2 provider with nginx installed and running (the same graph as `examples/homelab`):

```emela
import Mamela
import Ec2.{Instance}

fn main() {
  Mamela.run(|nodes, providers| {
    Ec2.provider(providers, |ec2| {
      app = ec2.launch(
        Instance(
          name: "app-server",
          image_id: "ami-0123456789abcdef0",
          instance_type: "t3.small",
          subnet_id: "subnet-0123456789abcdef0",
          security_group_id: "sg-0123456789abcdef0",
          root_device: "/dev/sda1",
          disk_gib: 10,
        ),
      )
      with m = nodes.Machine(app) {
        m.package("nginx")
        Mamela.running(m, "nginx")
      }
    })
  })
}
```

Resources are added only through capabilities ([ADR 0017](docs/adr/0017-capabilities-in-declarations.md)). `Mamela.run` gives the body two root capabilities that declare nothing themselves: `nodes` opens a machine (`with m = nodes.Machine(node)`), on which only that node's packages, services, files, users, APT sources and upgrades and mamelet release can be declared, and `providers` goes to a provider's Pome (`Ec2.provider(providers, ...)`), which opens its own provider. A Pome given a root capability may declare anything, so the operator trusts it by its hash in `Pome.lock` (`[trusted_pomes]` in `mamela.providers.toml`, which `mamela provider pin <declaration-dir>` prints; [ADR 0018](docs/adr/0018-trusted-pomes.md)); Mamela's own Pome is one of them. To reuse a part, or to hand code to others, write it as a recipe typed by the effects it takes (`fn web(m: use Mamela.Packages + Mamela.Services)`, as `examples/homelab` does): the compiler stops a recipe from declaring anything else. The types say what a recipe may declare, not whether it is safe: the Control Plane's policy, approvals and guards decide that.

[**mamela-apt**](pome/apt/src/lib.emel) is an Emela recipe Pome for package groups, signed APT sources and upgrades from selected origins. The [APT example](examples/apt/src/main.emel) uses the local Pome until its first release. Run `go run ./cmd/mamela eval --twice examples/apt` to inspect its graph. The example uses a fictitious repository and key. [The design notes](docs/design/emela-node-recipes.md) explain how the Control Plane and mamelet verify the resulting changes.

[**Portable compute**](examples/portable) runs one Emela recipe through the Proxmox Pome and the EC2 example. It uses the same package and service recipe on both machines. [**Systemd**](pome/systemd/src/lib.emel) generates units for applications under `/opt`. Both use existing resource kinds. Inspect the seven resources and their dependencies offline with `go run ./cmd/mamela caps --json examples/portable`.

[**Site boundaries**](docs/declaration-requirements.md#boundary) let an administrator limit each stack independently of the declaration's lock. `mamela caps --boundary` prints a candidate and `mamela caps --site FILE` checks the current declaration against the site's ceiling. The [ACL report](examples/portable/acl) and [application grant examples](examples/grants) only produce data for review.

The examples use the Mamela Pome in this checkout (`[replace]` in their `Pome.toml`), so run them from the checkout (an example copied out alone fails with MAM-EVAL-0104); their `[dependencies]` name the version of that checkout, which `scripts/check.sh` enforces. That version is 0.6.0: it adds `nodes.Nodes(nodes, kinds)`, which gives a role Pome (K3s) only the kinds and nodes that `main` writes, and records them in the graph (`grants`, which needs a Mamela binary that reads it; [ADR 0022](docs/adr/0022-narrowed-node-capabilities.md)). The published v0.5.0 replaced the `Graph |>` API of the earlier versions with capabilities, writes the same graph JSON, and requires Emela 0.29.0 or later. The earlier `pome/mamela/v*` tags have the `Graph |>` API (v0.3.1 adds `Mamela.mamelet`; v0.3.2 goes with the Mamela of the 2026-11-17 audit fixes; v0.4.0 adds the `linux` node extension: `Mamela.file`, `Mamela.user`, `Mamela.apt_repo`, `Mamela.artifact`, which need mamelet 0.10.0 on the node, ADR 0016; v0.4.1 adds `Mamela.file_from`, whose content is a file of the declaration's Pome (`contentFrom`, which needs a Mamela binary that reads it), and the shorthands `Mamela.running`, `Mamela.system_user`, `Mamela.systemd_service` and `Mamela.systemd_service_from`; and `Mamela.artifact_pinned` and `Mamela.apt_repo_pinned`, whose sha256 `mamela pin` writes into the declaration's `mamela.sum`; v0.4.2 adds `Mamela.apt_upgrades` and `Mamela.debian_security_upgrades`, the approved upgrades of a node's installed packages from APT origins such as Debian's security archive, `NodeAptUpgrades`, and the `check` (`Mamela.Nginx`: `nginx -t`, the files put back if it fails) and `reload` of `Mamela.File` and `Mamela.FileFrom`, which need mamelet 0.11.0 on the node). None of those builds these examples (v0.2.0 has the even older `Vm` API). How a Pome version is raised, tagged and taken into use, and which Mamela binary a version needs: [docs/releasing.md](docs/releasing.md).

For a separate project, use `emela new`, declare the Mamela and provider dependencies in `Pome.toml`, and use `[replace]` entries pointing at their local Pomes until compatible versions are published (a path is relative to that `Pome.toml`; where it leads nowhere, Mamela stops with MAM-EVAL-0104). The examples' `Pome.toml` files show the required dependencies. A Pome from `[replace]` cannot be trusted with a root capability: `mamela plan` warns about it (MAM-PRV-0014), and refuses it with `strict_pins = true`. Evaluation alone does not create infrastructure.

If you use mise, `mise use go@1.27.3 github:emela-lang/emela@0.29.1 wasmtime@50.0.1` gives you the
same emela and wasmtime, and Mamela uses them from PATH. `mamela toolchain` shows which toolchain
and Pome cache Mamela uses. Mamela runs only the exact
emela and wasmtime of [`toolchain.lock`](toolchain.lock): another build could turn the same
declaration into a different graph.

Use [declaration requirements](docs/declaration-requirements.md) to reject a missing machine, an omitted provider field or a missing node kind. Commit `mamela.require.toml` with the stack for offline checks. An operator can enforce the minimum independently at plan and apply with `[[declaration]]` in the site file.

## Review a declaration offline

`mamela check --review DIR` groups operations and permissions from an exact `mamela.caps`. Add `--resource 'KIND NAME'` before the directory to focus on one resource. Observation requirements and execution order stay visible. The report does not check the operator's credentials or authorize a change.

For a refactor, run `mamela check --same-as origin/main DIR`. This compares the stack name, canonical graph and capabilities. A change to disk size can leave the permissions unchanged, so `check --diff` alone cannot establish equivalence. Use `mamela plan` to inspect changes against observations.

## Develop

With [mise](https://mise.jdx.dev/):

```sh
mise trust && mise install      # Go, Node.js, emela, wasmtime (mise.lock), then .tools/ and the Pome dependencies
mise run check                  # every check that CI runs
go run ./cmd/mamela eval examples/homelab   # finds the toolchain by itself, from anywhere in the repository
```

Without mise: install Go (any version that can fetch the one in `go.mod`), Node.js (the version in
`mise.toml`, for `emela test`), git and tar (and xz on Linux), then run `scripts/install-toolchain.sh`
and `scripts/check.sh`.

## Documents

- [Architecture](docs/architecture.md) / [Development plan](docs/development.md) / [Lab](docs/lab.md) / [Releasing Pomes](docs/releasing.md)
- [Emela / WASM evaluation findings](docs/emela-wasm.md) / [`mamela-graph/v1`](docs/graph-schema.md) / [Reason codes](docs/reason-codes.md) / [ADR 0017: declarations through capabilities (proposal)](docs/adr/0017-capabilities-in-declarations.md), [ADR 0018: trusted Pomes (proposal)](docs/adr/0018-trusted-pomes.md), [ADR 0019: existing k3s clusters (observe and upgrade one node at a time)](docs/adr/0019-existing-k3s-clusters.md), [ADR 0020: health monitoring (proposal)](docs/adr/0020-health.md), [ADR 0021: what a declaration can do, read from its code (`mamela.caps`, proposal)](docs/adr/0021-capabilities-readable-from-code.md), [ADR 0022: narrowed capabilities for role Pomes (proposal)](docs/adr/0022-narrowed-node-capabilities.md), [ADR 0023: generation in Emela, decisions in Go (proposal; K3s Pome 0.3.1 `K3s.Helm`)](docs/adr/0023-generate-in-emela-decide-in-go.md), [ADR 0024: portable recipes and site boundaries (proposal)](docs/adr/0024-portable-capabilities-and-boundaries.md)
- [Design: declaration inputs (files referenced by path, `mamela.sum` and `mamela pin`)](docs/design/declaration-inputs.md) (adopted; being implemented)
- [Writing a provider](docs/provider-authoring.md) (`mamela provider new` writes one that passes its tests) / [ADR 0002: the provider contract](docs/adr/0002-provider-contract.md) / [ADR 0006: Proxmox out of the core](docs/adr/0006-proxmox-out-of-core.md) / [ADR 0009: provider kit, generated Pomes, moving from Terraform](docs/adr/0009-provider-kit-and-imports.md)
- [Running from a repository of declarations with mamelacd (pull requests, approval by comment)](docs/gitops.md) / [ADR 0010](docs/adr/0010-gitops-from-the-control-plane.md), [ADR 0012](docs/adr/0012-mamelacd.md) (its trust boundary: section 6), [ADR 0011: continuous sync and checks while writing (proposal)](docs/adr/0011-continuous-sync-and-authoring-checks.md)

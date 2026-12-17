# One web recipe, two machine providers

Run these commands from the Mamela checkout after installing the pinned toolchain. Everything here runs offline. The placements, image identifiers and permission inventory are fictitious. Do not apply this example.

```sh
go run ./cmd/mamela eval --twice examples/portable
go run ./cmd/mamela caps examples/portable
go run ./cmd/mamela caps --boundary examples/portable
```

[Recipe.web_server](src/recipe.emel) asks for Ubuntu 24.04, 2 vCPUs, 4096 MiB of memory and 32 GiB of disk. The [adapters](src/adapters.emel) require only the provider's VM or instance capability. [Main](src/main.emel) chooses the placements. Neither the OS recipe nor the machine recipe can open an arbitrary provider. The EC2 adapter accepts just one CPU and memory profile. The operator must verify that the selected AMI supplies the requested OS and device layout. Neither adapter opens a port.

`Compute.Storage.root_disk` describes a boot disk in GiB. `Compute.Network.address` carries a `Mamela.Network`. Proxmox preserves DHCP or a static address. The EC2 example rejects a static address and any disk smaller than 8 GiB. Both adapters validate the complete machine even if the caller constructs it directly. [ADR 0025](../../docs/adr/0025-execution-and-standalone-control-plane.md) lists the same requirements for a future GCP adapter. Independent volumes, buckets and firewall rules are outside these two effects.

| Machine | Prerequisite | Machine resource | On the machine |
|---|---|---|---|
| web-local | ProxmoxTemplate ubuntu-24.04-example-node | ProxmoxVM web-local | NodePackage and NodeService for nginx |
| web-remote | Explicit example AMI, subnet and security group | Ec2Instance web-remote | NodePackage and NodeService for nginx |

The seven resources use the existing v2 graph. Proxmox comes from its locked external Pome at v0.4.1. EC2 uses the [example provider](../ec2). The [tests](test/portable_test.emel) compare each adapter with its direct provider declaration.

## Trace possible calls and privileges

```sh
go run ./cmd/mamela caps --json \
  --catalog .tools/pomes/github.com/ieyoukan/mamela-proxmox/pome@v0.4.1/catalogs/proxmox.json \
  --catalog examples/ec2/pome/catalogs/ec2.json \
  examples/portable
```

In `mamela-capabilities/v1`, find `ProxmoxVM web-local`. Its `after` names the template. The `create-vm` operation includes the API call templates and a `VM.Allocate` need on `/pool/example-pool`. Follow `NodePackage web-local/nginx` back through `machine` to the VM. Its executor is mamelet and its need is a conditional, one-time `apt.install`. The operation and expiration are bound when the grant is issued.

The JSON describes possibilities, including unsupported and explicit operations. A call without a matching catalog is marked `unclassified`. The preview never sets the Control Plane's catalogs. Only a plan with an observation and policy can show what would run now. The site administrator can review a separate [capability ceiling](../../docs/declaration-requirements.md#boundary).

## Compare the Proxmox permissions

```sh
go run ./cmd/mamela caps --json examples/portable |
  go run ./examples/portable/acl examples/portable/acl/example.json
```

The [report](acl/main.go) consumes the Proxmox requirements from that trace. The [inventory](acl/example.json) supplies independent observation bindings and effective privileges per exact path. Supply any real inventory outside the checkout. Resolve group membership, inheritance and token restrictions before comparing. An empty array means a known absence of privileges. A missing target or null array stops the comparison. The report never contacts Proxmox.

- `required` groups the possible planned operations, including removals, and observation by path.
- `explicitOnly` lists additional privileges needed only for explicit operations.
- `missing` and `extra` compare the inventory with `required`. An extra privilege may support another stack or an explicit operation. Check its use before changing anything.

The example lacks `VM.Allocate` and has an extra `VM.Migrate` on `/pool/example-pool`. The comparison only covers the supplied inventory. Verify live access independently. A provider's pinned setup scripts and the host's enforcement remain separate.

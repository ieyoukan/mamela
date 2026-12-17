# Reviewed application grants

The [declaration](src/main.emel) imports two independent provider Pomes. The values identify fictitious objects. Use this checkout for evaluation and loopback tests only.

| Resource | Input | Provider operations |
|---|---|---|
| [IamAttachment](../iam/pome) | An existing application role name and a reviewed customer-managed policy ARN | [ListAttachedRolePolicies](https://docs.aws.amazon.com/IAM/latest/APIReference/API_ListAttachedRolePolicies.html) and [AttachRolePolicy](https://docs.aws.amazon.com/IAM/latest/APIReference/API_AttachRolePolicy.html) |
| [PoolAuditor](../acl/pome) | An existing application user and a named pool path | [Proxmox ACL API](https://raw.githubusercontent.com/proxmox/pve-access-control/master/src/PVE/API2/ACL.pm), GET and PUT with one user, one pool, PVEAuditor and propagation disabled |

The common fields are a logical name, an application principal and a target. The kinds deliberately have different meanings. Selecting a different kind does not migrate a policy, transfer ownership or revoke an existing grant. These providers have no operation for deletion, adoption, inline policy editing or credential management. The [offline policy generators](../grants) never feed these API calls automatically.

## Review offline

```sh
go run ./cmd/mamela eval --twice examples/access
go run ./cmd/mamela caps --json \
  --catalog examples/iam/pome/catalogs/iam.json \
  --catalog examples/acl/pome/catalogs/acl.json examples/access
go run ./cmd/mamela caps --boundary examples/access
go test ./examples/accessprovider
go test ./cmd/mamela -run '^TestApprovedAccessProviders$'
```

The CLI test uses local HTTP fakes and a temporary SQLite database. It checks the wire requests, approval, a narrowed allowlist, a second observation and convergence. The two WASI programs can be rebuilt with `examples/accessprovider/build.sh` using the pinned Go release.

## Operator controls

Use a separate administrator to review the host configuration, trust roots, credentials, catalog values, program hashes, the grant pairs in the guard and the stack boundary. Keep the default manual approvals for these resources. A policy that enables automatic provider creates may otherwise authorize these changes. Review each exact plan. Removing a declaration **retains its grants**.

The following fragment illustrates the settings consumed by these providers. It omits hashes and credentials and uses invented names. For a real deployment use independently reviewed, pinned Pomes and catalogs, a reviewed `mamela.caps`, and a site with `[[boundary]]`. Local Pome replacements in this checkout do not satisfy strict trust pinning. Never test this example against the shared lab.

```toml
[provider.iam-grant]
api_url = "https://iam.amazonaws.com"
auth = "aws-sigv4"
profile = "example-controller"
service = "iam"
region = "us-east-1"
catalog = "pome:iam"

[provider.iam-grant.guard]
controller = "example-controller"
allow = [{ principal = "mamela-app-example", target = "arn:aws:iam::111122223333:policy/mamela-app-example" }]

[provider.pool-grant]
api_url = "https://cluster.example.invalid:8006/api2/json"
auth = "proxmox"
token_id = "controller@pve!example"
token_file = "/etc/mamela/secrets/example"
catalog = "pome:acl"

[provider.pool-grant.guard]
controller = "controller@pve"
allow = [{ principal = "mamela-app-example@pve", target = "/pool/mamela-example" }]
```

- The controller is the actual IAM role name or the Proxmox user owning the API token. The guard rejects a matching application principal. The administrator must verify that the credentials resolve to that principal. Reserve the `mamela-app-` namespace for workloads only. Independently prevent the controller from managing its own identities, assuming those roles, or modifying the approved policy documents.
- The host checks the provider's API calls against [IAM](../iam/pome/catalogs/iam.json) and [ACL](../acl/pome/catalogs/acl.json) catalogs. Each example allows only a single pair. The guard checks the pair together even when a site adds several allowed values. Keep write credentials scoped to the approved resources. Give the observer enough visibility to distinguish absence from a filtered result.
- A truncated IAM list, an unrecognized response or a conflicting ACL on the user and path stops the operation. The IAM adapter observes the attachment by ARN. Changes to the policy document behind the ARN require independent monitoring. Neither adapter computes effective permissions through nested groups or inheritance.
- A read precedes each write. The provider reads again to confirm a successful response. A lost response or delayed visibility calls for another observation before any retry. An unrelated pre-existing relationship conveys no creation record to the Control Plane.

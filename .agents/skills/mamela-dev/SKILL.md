---
name: mamela-dev
description: Implement or design Mamela's safe IaC controller, Resource Graph, SQLite store, provider contract (guards, explicit operations, scripts), Emela/WASM integration or pull-based Go agent. Use for Mamela development, first use, declaration reviews and interpreting mamelacd capability or health notifications.
license: Apache-2.0
metadata:
  compatibility: Go and the pinned Emela and Wasmtime binaries for local evaluation. Node.js for the full test suite. The mamelacd CLI can inspect stored capabilities without these tools.
  repository: github.com/ieyoukan/mamela
  version: "2"
---

# Mamela development skill

Mamela is a declarative, continuously reconciled IaC control plane, with Go Control Plane, SQLite, isolated providers (WASM) for each infrastructure, and a pull-based Go Agent (mamelet). The Emela side compiles the **desired state**; it is not allowed to perform changes directly. Mamela's core knows no particular infrastructure (ADR 0006): Proxmox is the provider in github.com/ieyoukan/mamela-proxmox, an AWS-style API the example in `examples/ec2`.

## First use and reviewing a declaration

- From the Mamela checkout, run `scripts/install-toolchain.sh` once, then `go run ./cmd/mamela toolchain`, `go run ./cmd/mamela eval --twice examples/homelab` and `go run ./cmd/mamela caps examples/homelab`. The examples use relative Pome replacements. Keep the checkout intact. These steps need no infrastructure credentials.
- For a deployed stack use its pinned binary, matching toolchain and verified Pome cache. Review the providers, catalogs and root-capability Pome hashes before pinning. Check `mamela pin --check <dir>`, `mamela caps --check <dir>` for stacks with those locks and `mamela check --diff <base> <dir>` for a proposed change. Review generated differences before committing new locks. A repository lock can be edited in the same pull request.
- A capability lock limits what a declaration can do. Required fields and resources belong in `mamela.require.toml`. To enforce them independently, configure the site for every stack. Bind non-secret site values only to required fields and names. They can appear in plans or snapshots. See [declaration requirements](../../../docs/declaration-requirements.md).

## When someone asks about a mamelacd alert

1. Identify the repository, directory, commit, baseline and time. Distinguish the capability comparison, deployment status and health check. An in-sync stack may still be degraded. Unknown health gives no assurance about the application.
2. As the daemon user, run `mamelacd caps --config <file> --dir <dir>` for a read-only comparison of the stored head plan and current baseline without GitHub or a new evaluation. For health, use the running version of `mamelacd status --config <file>`. A newer status binary may migrate an older database. Match both SHAs before attributing the result to an alert. For older revisions, use the exact checkout and cached dependencies for both sides with `mamela check --diff`. Report any missing evidence.
3. Compare full added and removed lines by resource, operation, privilege and target. A path change can produce both signs. A removed operation line does not record its execution. Order lines describe scheduling constraints. Check effective provider permissions and the guard separately. Verify what actually ran from plan outcomes, operations and explicit operations.
4. An expanded in-sync head keeps the old baseline. Repeated notifications can overlap. With push sync, check `capability_expansion` (default `push`, optional `host`). A successful capability status is informational. Never approve a plan, change ACLs or reset a baseline just to dismiss a notice.
5. For a health warning read the full reason, identify the shared dependency and check pressure over time. Separate limits from usage and host accounting from guest metrics. Avoid adding overlapping counters. Keep host-specific facts out of public diagnostics. See [GitOps](../../../docs/gitops.md) and [reason codes](../../../docs/reason-codes.md).

## Before implementing controller changes

1. Read `docs/architecture.md`, `docs/development.md`, `docs/lab.md`, `docs/provider-authoring.md`, and the ADRs in `docs/adr/` (0001 SQLite … 0006 Proxmox out of core).
2. Identify whether the task is DSL evaluation, graph validation, state persistence, reconciliation, provider, agent, or CLI; keep these layers separate.
3. If Emela syntax / effects / WASM output matter, inspect [upstream README](https://github.com/emela-lang/emela) and `spec/` of the current Emela repository. The mirrored `emela-spec` skill refers to upstream checkout paths and tools.
4. Check real compiler behavior with `emela check` / `emela run` where possible; do not invent Emela standard-library APIs or output ABIs.

## Implementation workflow

1. Define behavior with a resource example, expected observation, safety decision, failure/retry scenario and a test.
2. Add typed resource/graph validation before connecting to the provider or agent.
3. Make the planner produce explicit, reviewable operations with resource identity, generation, preconditions and plan digest.
4. Use a deterministic policy that returns **Auto / ApprovalRequired / Denied**. Unknown actions are Denied.
5. Persist operation intent to SQLite before side effects. Implement re-observation and idempotent retry for uncertain outcomes.
6. Implement provider/agent behavior behind small Go interfaces so tests use in-memory fake adapters. A provider passes `provider/providertest` (convergence, kept undeclared resources, lost and unsent requests, guard, explicit operations).
7. Test rejection, simultaneous updates, interrupted operations and stale observations before allowing write operations in a live environment.

## Safety invariants

- Emela/WASM runs without arbitrary network/host filesystem/infrastructure credentials; `main.wasm` imports are checked against an allowlist (stdout, stderr, exit) before running. Providers run as WASM too, and reach their API only through the host, which checks every request against the catalog and the change's permit. Catalogs are data in the provider's Pome, chosen by the operator (ADR 0008); the core ships none.
- Evaluation and planning are deterministic: same inputs produce the same graph digest and plan digest.
- Check recorded creation or explicit adoption before managing a resource. Foreign resources are read-only. A provider marker alone is insufficient.
- Source removal deletes only what that declaration made (stack), only for kinds whose provider marks a removing operation, and only after an approval made on the Control Plane's host (ADR 0013). Restarting and adopting are explicit operations a person confirms by name (`mamela act --confirm`), never planned.
- Safety checks of an infrastructure (boundary, quotas, others' resources unchanged) are the provider's guard, run before and after every apply; a block sends nothing.
- A package install is not automatically safe; maintainer scripts can be privileged.
- mTLS identity alone is insufficient: Agent also validates node binding, revision signature, expiry and local policy.
- A `Ready` status means observed readiness, not merely matching `observedGeneration`.
- Observed State is time-stamped and can be stale.
- Never record secrets, long-lived bootstrap tokens or credentials in resource graph, logs or test fixtures.
- No automatic destructive actions or arbitrary shell execution.
- Production changes require separate authorization and explicit opt-in.
- When safety cannot be established, report a Blocked/ApprovalRequired outcome instead of guessing.

## Validation

- Everything: `scripts/install-toolchain.sh` once, then `scripts/check.sh`.
- Go: `go test ./...`. Toolchain-dependent tests skip without `.tools/bin` unless `MAMELA_REQUIRE_TOOLCHAIN=1`.
- Emela: `emela fmt --check`, `emela check`, `emela test` in the Pome root, and `emela build --target wasm` only after checking runtime/tool prerequisites.
- The Graph ABI is one `mamela-graph/v1` JSON document on stdout (`mamela-graph/v2` with providers' resources) (Emela v0.29 has no user WASM exports; JSON is written with `x/json` v0.3.1, though `Std.Json` exists since 0.28; `emela build` does not check the Pome cache against Pome.lock, so the evaluator runs `emela pome verify` first). Decode strictly: reject unknown fields, duplicate keys, trailing data and floats. Use the exact executables from `toolchain.lock`.
- Live infrastructure tests only with `MAMELA_LAB=1`, through a provider with a guard (docs/lab.md; for Proxmox, docs/lab.md of mamela-proxmox).
- Document unsupported behavior as a limitation rather than asserting it is implemented.

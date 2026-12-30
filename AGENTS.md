# Agent guidance for Mamela

Mamela is an early-stage, safety-first infrastructure controller, not the upstream Emela compiler. See [docs/architecture.md](docs/architecture.md), [docs/development.md](docs/development.md), [docs/lab.md](docs/lab.md), and [docs/adr/0001-sqlite.md](docs/adr/0001-sqlite.md) before implementing. Design goals: deterministic, human-friendly, safe by default.

## Development rules

- Source code and technical identifiers in English; discussion can be in Japanese.
- Emela is used for Desired State generation only. NEVER make user-supplied Emela code directly execute Proxmox, SSH, apt, arbitrary shell, or other infrastructure-changing host functions.
- Pure Emela generators may derive desired configuration, documents, types and dependencies from declaration inputs (ADR 0023). Route infrastructure changes through existing effects and validated kinds. Go must check the result independently and retain diffing, planning, policy and execution.
- All real changes run through Go-validated resource schemas, ownership, operation intent, explicit policy decisions and a reconciler/agent adapter.
- Default-deny destructive changes. Removing a resource from a declaration deletes its object only when that declaration made it (the stack, its Pome's name, is in the creation record) and the provider's kind has a removing operation (ADR 0013). The deletion is shown in the plan, runs last, and is approved only on the Control Plane's host: the local API refuses to approve a plan that deletes. Objects of another declaration, from before stacks, Foreign ones, packages and services are kept.
- Treat WASM as a sandbox, NOT as proof that an infrastructure operation is safe.
- Emela v0.29 WASM output can only talk to the host via stdout (user `@export`/`@external` on WASM are compile errors). The Graph ABI is one `mamela-graph/v1` JSON document on stdout (`mamela-graph/v2` when it has resources of external providers), written with `x/json` v0.3.1 (`Std.Json` is in std since 0.28; moving to it changes the Pome's API and is its own step); Go decodes it strictly with `encoding/json/v2`. Dependencies are built offline from `.tools/pomes` (filled by `scripts/install-toolchain.sh`), and the evaluator runs `emela pome verify` before every build because `emela build` does not check the cache against Pome.lock. Reject any `main.wasm` whose top-level imports go beyond `wasi:cli/{stdout,stderr,exit,types}@0.3.0` (`internal/component`).
- Evaluation and planning MUST be deterministic: no wall clock, randomness, environment or map iteration order in those paths. Time enters only through observation snapshots / fake clocks. Pin toolchain versions.
- User-facing output (plan, errors) MUST say what changes, why, and how to resolve it, with stable reason codes.
- The MVP is single Control Plane with SQLite. Do not silently introduce PostgreSQL, etcd or distributed SQLite.
- For external API operations, record intent first, re-observe after uncertain outcomes and avoid assuming exactly-once execution.
- Agent must verify node identity, revision digest/signature, validity and local safety constraints before applying.
- Test rejection cases and interrupted/retried operations, not only happy paths.
- Mamela's core knows no particular infrastructure (ADR 0006). Machines are providers' node kinds; safety checks (guards), explicit operations (delete, reboot, adopt) and root setup scripts belong to the provider's contract, enforced by Mamela. Do not add infrastructure-specific code (Proxmox, AWS) to the core.
- API catalogs (each call's effect, bind, values, measures) are data the provider's author writes and ships in the provider's Pome (ADR 0008, `mamela-catalog/v1`); the operator names one (`catalog = "pome:<name>"`) and the host classifies every request the program sends with it. The core ships none, and a provider program never classifies its own calls.
- No live Proxmox, cloud or package-changing tests by default in CI. Require explicit opt-in (`MAMELA_LAB=1`).
- The lab Proxmox cluster runs unrelated production guests. Live Proxmox tests go only through the mamela-proxmox provider (https://github.com/ieyoukan/mamela-proxmox) and its guard: only touch guests inside the Mamela pool, VMID range and tag; everything else is `Foreign` and read-only. Run `mamela guard` before, and let `mamela apply` / `mamela act` run the guard before and after (docs/lab.md; the Proxmox procedure is in mamela-proxmox's docs/lab.md).
- Rebooting and adopting are never planned, and deleting is planned only as ADR 0013's removal; otherwise they are a provider's explicit operation through `mamela act --confirm <name>`. `mamela import terraform` (ADR 0009) only writes declarations and records what may be adopted; it never adopts or changes anything. gitops is mamelacd (ADR 0010, 0012), a separate program with only a GitHub token: it asks the Control Plane's local API (`mamela api`, a Unix socket) to plan, approve on an approver's comment of the exact digest, and apply only the declaration at the head of the branch; the API offers no explicit operation, import, state or credential, and does not approve a plan that deletes or writes a k3s manifest (cluster-admin). With `sync = "push"` (ADR 0014, opt-in) an author's push to the branch is the approval of any other plan. Trust boundary: ADR 0012 section 6.
- This repository is public: never commit lab hostnames, addresses, guest inventories or tokens. Site values live in gitignored `mamela.site.toml`, `mamela.providers.toml` (provider endpoints, token IDs and secret file paths) and `lab/local/`.
- Do not claim conceptual Emela DSL examples in docs are valid syntax or shipped APIs.

## Core/provider boundary

1. Can the target be added by changing only the provider and its Pome/catalog? If so, leave core unchanged.
2. Does core need to know only who may do what to which target and within what limits? Core enforces that contract; service API and resource/value semantics stay in the provider and its catalog.
3. Can another implementation of the same provider contract be swapped in without changing declarations or what `mamela caps` means? Preserve both, including what capabilities permit and prohibit.

For a core change, the PR must explain which generic primitive is missing and why the existing provider contract cannot express or enforce it. The bundled node support for k3s, systemd and APT is an exception for enforcing node capabilities, not a precedent for adding service-specific logic to core.

## Emela skills

The upstream Emela skills are mirrored, unmodified, under `.agents/skills/`:
- `emela-spec`: upstream language specification lookup. Run `scripts/spec` in a current **Emela source checkout**. For Mamela's pinned compiler consult the matching release tag (v0.29.1 uses `python3 scripts/spec.py`).
- `emela-proposal`: proposing **changes to Emela itself** in a checkout of [emela-lang/spec](https://github.com/emela-lang/spec), the canonical specification.
- `emela-implement`: implementing accepted **Emela compiler/specification changes**; NOT a generic Mamela implementation skill.

For normal Mamela development, use `mamela-dev` in `.agents/skills/mamela-dev/SKILL.md`. Consult upstream docs at https://github.com/emela-lang/emela/tree/main/spec and https://github.com/emela-lang/emela/blob/main/README.md before assuming Emela capabilities. The older `emela-lang/specification` repository describes the 0.1x language and is not the primary reference.

Claude-facing `.claude/skills/` entries are symlinks to canonical `.agents/skills/` entries. Use `node scripts/emela-skills.mjs --update` to refresh the three mirrors together. Review upstream instructions and the lock before merging (see [development](docs/development.md#emela-skills)). The compiler version is set separately by `toolchain.lock`.

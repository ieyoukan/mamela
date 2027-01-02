package mamelet

// Release is mamelet's release. A mamelet built by scripts/build-mamelet.sh reports it with the
// commit it was built from ("0.10.0+849289e") as its version, and the plan names that version when a
// node's mamelet is too old for what is declared on it (MAM-PLAN-0122).
//
// 0.10.0 brought the generic wire of node extensions (the revision's ext, the report's extensions,
// ext and extRefused: noderev's ext.go) and with it the linux extension (NodeFile). A Control Plane
// of that wire reads the reports of older mamelets, and gives them no ext; an older Control Plane
// cannot read the reports of a 0.10.0 mamelet. Update the Control Plane first, then the mamelets
// (docs/mamelet-update.md).
//
// 0.11.0 added members to the linux part (NodeAptUpgrades, NodeFile's check and reload) within its
// Version 1: a 0.10.0 mamelet refuses a part that has them (MAM-PLAN-0122, "update it") and writes
// nothing, and takes a part without them as before.
//
// 0.12.0 brought the k3s-existing extension (NodeK3sExisting, ADR 0019), a part of its own (version 1):
// an older mamelet does not list it, so the Control Plane gives it no such part, and the plan of an
// existing cluster's member there says to update mamelet (MAM-PLAN-0122).
//
// 0.12.1 reads the etcd of k3s as it is served (the wire is the same): the member list and the local
// member's /health from k3s's HTTP port of etcd (https://127.0.0.1:2382), and each member's status
// with one gRPC call on its client port (2379 serves gRPC only). 0.12.0 asked 2379 over HTTP and could
// never read it, so a server's plan waited (MAM-PLAN-0125) and no server was upgraded; update it.
//
// 0.12.2 observes and makes the CLI links of k3s (kubectl, crictl, ctr) on an existing cluster's
// member that declares them (NodeK3sExistingLinks, ADR 0019's addendum): it lists the k3s-existing
// extension at version 2, whose part may have members "links" and "relink". The Control Plane puts
// them only into the part of a node whose mamelet lists version 2, so a 0.12.1 mamelet keeps getting
// the part it reads, and only the links of its node are blocked (MAM-PLAN-0122).
//
// 0.13.0 adds apt-freeze v1, negotiated separately from the linux wire.
const Release = "0.13.0"

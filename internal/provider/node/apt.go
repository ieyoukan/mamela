package node

import (
	"context"
	"fmt"

	"github.com/ieyoukan/mamela/internal/noderev"
)

func findPackage(r *noderev.Revision, name string) *noderev.Package {
	for i := range r.Packages {
		if r.Packages[i].Name == name {
			return &r.Packages[i]
		}
	}
	return nil
}

// grantPackage binds the install to the change set the approved plan displayed.
func grantPackage(_ context.Context, q GrantRequest) (Grant, bool, error) {
	spec := q.Step.Resource.NodePackage
	if spec == nil {
		return Grant{}, false, nil
	}
	node, name := spec.Node, spec.Package
	digest := q.Approved("changeSet")
	if digest == "" {
		return Grant{}, true, fmt.Errorf("install %s: the approved plan has no change set", name)
	}
	g := Grant{Node: node, What: "install " + name}
	g.Put = func(rev *noderev.Revision, once func(string) noderev.Once) error {
		pk := findPackage(rev, name)
		if pk == nil {
			return fmt.Errorf("package %s is not in the revision of %s (plan again)", name, node)
		}
		permission := once(noderev.ActionInstall)
		pk.Install = &noderev.Install{Operation: permission.Operation, Attempt: permission.Attempt, ChangeSet: digest, Expires: permission.Expires}
		return nil
	}
	return g, true, nil
}

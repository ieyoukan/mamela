package node

import (
	"context"
	"fmt"

	"github.com/ieyoukan/mamela/internal/noderev"
)

// grantMamelet grants exactly the release the approved plan showed.
func grantMamelet(_ context.Context, q GrantRequest) (Grant, bool, error) {
	spec := q.Step.Resource.NodeMamelet
	if spec == nil {
		return Grant{}, false, nil
	}
	m := *spec
	if want := q.Approved("sha256"); want != m.SHA256 {
		return Grant{}, true, fmt.Errorf("the approved plan updates mamelet to %q, the declaration pins %q (plan again)", want, m.SHA256)
	}
	g := Grant{Node: m.Node, What: "update mamelet to " + m.SHA256[:min(12, len(m.SHA256))]}
	g.Put = func(rev *noderev.Revision, once func(string) noderev.Once) error {
		rev.Mamelet = &noderev.MameletUpdate{SHA256: m.SHA256, Once: once(noderev.ActionUpdate)}
		return nil
	}
	return g, true, nil
}

package ext_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/graph"
)

// A declared start, stop, restart or reload of k3s on a member of an existing cluster would restart
// it outside the cluster's gates (several servers in one apply): the declaration is refused, whatever
// the kind that would do it (ADR 0019). Other services, and k3s on a machine that is no member, are
// not concerned.
func TestNoDeclaredRestartOfK3sOnAnExistingMember(t *testing.T) {
	const sum = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	decode := func(extra ...string) error {
		rs := []string{
			`{"kind":"TestVM","name":"k3s-1","provider":"test","spec":{}}`,
			`{"kind":"TestVM","name":"web","provider":"test","spec":{}}`,
			`{"kind":"NodeK3sExisting","name":"k3s-1/k3s","spec":{"cluster":"home","join":"https://k3s.example.internal:6443","node":"k3s-1","role":"server","sha256":"` + sum + `","version":"v1.33.6+k3s1"}}`,
		}
		_, err := graph.Decode([]byte(`{"schema":"mamela-graph/v2","resources":[` + strings.Join(append(rs, extra...), ",") + `]}`))
		return err
	}
	if err := decode(); err != nil {
		t.Fatal(err)
	}
	for name, res := range map[string]string{
		"a file that restarts k3s":        `{"kind":"NodeFile","name":"k3s-1/file/etc/x.conf","spec":{"node":"k3s-1","path":"/etc/x.conf","content":"x\n","restart":["k3s"]}}`,
		"a file that reloads k3s-agent":   `{"kind":"NodeFile","name":"k3s-1/file/etc/x.conf","spec":{"node":"k3s-1","path":"/etc/x.conf","content":"x\n","reload":["k3s-agent.service"]}}`,
		"an artifact that restarts k3s":   `{"kind":"NodeArtifact","name":"k3s-1/artifact/usr/local/bin/x","spec":{"node":"k3s-1","url":"https://example.com/x","sha256":"` + sum + `","path":"/usr/local/bin/x","restart":["k3s.service"]}}`,
		"k3s declared as a service":       `{"kind":"NodeService","name":"k3s-1/k3s","spec":{"node":"k3s-1","service":"k3s","enabled":true,"running":true}}`,
		"k3s-agent declared as a service": `{"kind":"NodeService","name":"k3s-1/k3s-agent","spec":{"node":"k3s-1","service":"k3s-agent","enabled":false,"running":false}}`,
	} {
		err := decode(res)
		var ge *graph.Error
		if !errors.As(err, &ge) || !strings.Contains(err.Error(), string(graph.CodeConflict)) || !strings.Contains(err.Error(), "ADR 0019") {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, res := range map[string]string{
		"another service on a member":    `{"kind":"NodeFile","name":"k3s-1/file/etc/x.conf","spec":{"node":"k3s-1","path":"/etc/x.conf","content":"x\n","restart":["nginx"]}}`,
		"k3s on a machine of no cluster": `{"kind":"NodeFile","name":"web/file/etc/x.conf","spec":{"node":"web","path":"/etc/x.conf","content":"x\n","restart":["k3s"]}}`,
	} {
		if err := decode(res); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

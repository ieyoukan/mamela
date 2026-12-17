package evaluate

import (
	"strings"
	"testing"
)

func TestControlPlaneProposal(t *testing.T) {
	const valid = `{"schema":"mamela-controlplane/v1","host":"controller","url":"https://127.0.0.1:8443","listen":"127.0.0.1:8443"}`
	if _, err := decodeControlPlane([]byte(valid)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.ReplaceAll(strings.Replace(valid, "127.0.0.1", "LOCALHOST.", 1), "127.0.0.1", "0.0.0.0"),
		strings.Replace(valid, "https://", "http://", 1), strings.Replace(valid, "127.0.0.1:8443\"}", "0.0.0.0:8443\"}", 1),
		strings.Replace(valid, "8443", "99999", 1), strings.Replace(valid, "controller", "../host", 1),
		strings.Replace(valid, "https://", "https://name:password@", 1), strings.Replace(valid, "{", `{"state_dir":"/tmp",`, 1),
		strings.Replace(valid, "{", `{"host":"another",`, 1), valid + valid,
	} {
		if _, err := decodeControlPlane([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

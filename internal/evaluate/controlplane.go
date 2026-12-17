package evaluate

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/ieyoukan/mamela/internal/noderev"
)

// ControlPlane is a proposal only. The generator cannot choose host paths,
// credentials, transport identities, policy or the API socket.
type ControlPlane struct {
	Schema string `json:"schema"`
	Host   string `json:"host"`
	URL    string `json:"url"`
	Listen string `json:"listen"`
}

func (e *Evaluator) ControlPlane(ctx context.Context, dir string) (ControlPlane, error) {
	result, err := e.runPome(ctx, dir)
	if err != nil {
		return ControlPlane{}, err
	}
	return decodeControlPlane(result.stdout)
}

func decodeControlPlane(raw []byte) (ControlPlane, error) {
	var p ControlPlane
	invalid := func() (ControlPlane, error) {
		return ControlPlane{}, fmt.Errorf("MAM-SITE-0310: invalid control plane proposal. Supply only mamela-controlplane/v1, a protected host name, an HTTPS URL with a port, and a literal listen IP and port. Keep loopback endpoints local")
	}
	validPort := func(s string) bool {
		n, err := strconv.ParseUint(s, 10, 16)
		return err == nil && n > 0 && strconv.FormatUint(n, 10) == s
	}
	if json.Unmarshal(raw, &p, json.RejectUnknownMembers(true)) != nil || p.Schema != "mamela-controlplane/v1" || !noderev.ValidNode(p.Host) || !noderev.ValidControlPlane(p.URL) {
		return invalid()
	}
	u, _ := url.Parse(p.URL)
	host, port, err := net.SplitHostPort(p.Listen)
	ip := net.ParseIP(host)
	if err != nil || ip == nil || !validPort(port) || !validPort(u.Port()) {
		return invalid()
	}
	if (strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "localhost") || net.ParseIP(u.Hostname()).IsLoopback()) && !ip.IsLoopback() {
		return invalid()
	}
	return p, nil
}

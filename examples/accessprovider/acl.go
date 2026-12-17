package accessprovider

import (
	"encoding/json/v2"
	"fmt"
	"regexp"

	"github.com/ieyoukan/mamela/provider/kit"
	"github.com/ieyoukan/mamela/provider/protocol"
)

var userID = regexp.MustCompile(`^mamela-app-[a-z0-9][a-z0-9-]{0,40}@pve$`)
var poolPath = regexp.MustCompile(`^/pool/mamela(-[a-z0-9][a-z0-9-]{0,40})?$`)

func ACL() *Provider {
	read := protocol.Call{Method: "GET", Path: "/access/acl"}
	return newProvider(adapter{name: "pool-grant", api: "pve-access", kind: "PoolAuditor", op: "grant-pool-audit",
		readScope: "/access", readPermission: "Sys.Audit", permission: "Permissions.Modify",
		read: read, write: protocol.Call{Method: "PUT", Path: read.Path, Form: []string{"path", "users", "roles", "propagate"}, Fixed: map[string]string{"roles": "PVEAuditor", "propagate": "0"}},
		principalKey: "users", targetKey: "path",
		valid: func(g Grant) bool { return userID.MatchString(g.Principal) && poolPath.MatchString(g.Target) },
		present: func(c *kit.Client, g Grant) (bool, error) {
			raw, err := c.Read(read, nil, nil)
			if err != nil {
				return false, err
			}
			return auditor(raw, g)
		}})
}

func auditor(raw []byte, g Grant) (bool, error) {
	var reply struct {
		Data []struct {
			Type      string `json:"type"`
			User      string `json:"ugid"`
			Path      string `json:"path"`
			Role      string `json:"roleid"`
			Propagate *int   `json:"propagate"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Data == nil {
		return false, fmt.Errorf("ACCESS-0004: invalid ACL response. Verify read access")
	}
	found := false
	for _, a := range reply.Data {
		if a.Type == "" || a.User == "" || a.Path == "" || a.Role == "" {
			return false, fmt.Errorf("ACCESS-0004: incomplete ACL. Check the endpoint")
		}
		if a.Type != "user" || a.User != g.Principal || a.Path != g.Target {
			continue
		}
		if found || a.Role != "PVEAuditor" || a.Propagate == nil || *a.Propagate != 0 {
			return false, fmt.Errorf("ACCESS-0004: conflicting access on %s. Review the existing ACL independently", g.Target)
		}
		found = true
	}
	return found, nil
}

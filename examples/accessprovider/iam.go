package accessprovider

import (
	"encoding/xml"
	"fmt"
	"regexp"

	"github.com/ieyoukan/mamela/provider/kit"
	"github.com/ieyoukan/mamela/provider/protocol"
)

var roleName = regexp.MustCompile(`^mamela-app-[a-z0-9][a-z0-9-]{0,52}$`)
var policyARN = regexp.MustCompile(`^arn:aws:iam::[0-9]{12}:policy/mamela-app-[a-z0-9][a-z0-9-]{0,99}$`)

func IAM() *Provider {
	call := func(action string, params ...string) protocol.Call {
		return protocol.Call{Method: "POST", Path: "/", Form: append([]string{"Action", "Version", "RoleName"}, params...), Fixed: map[string]string{"Action": action, "Version": "2010-05-08"}}
	}
	read := call("ListAttachedRolePolicies")
	return newProvider(adapter{name: "iam-grant", api: "iam", kind: "IamAttachment", op: "attach-application-policy",
		readScope: "iam", readPermission: "iam:ListAttachedRolePolicies", permission: "iam:AttachRolePolicy",
		read: read, write: call("AttachRolePolicy", "PolicyArn"), principalKey: "RoleName", targetKey: "PolicyArn",
		valid: func(g Grant) bool { return roleName.MatchString(g.Principal) && policyARN.MatchString(g.Target) },
		present: func(c *kit.Client, g Grant) (bool, error) {
			raw, err := c.Read(read, nil, map[string][]string{"RoleName": {g.Principal}})
			if err != nil {
				return false, err
			}
			return attached(raw, g.Target)
		}})
}

func attached(raw []byte, target string) (bool, error) {
	var reply struct {
		XMLName xml.Name `xml:"ListAttachedRolePoliciesResponse"`
		Result  struct {
			Truncated *bool `xml:"IsTruncated"`
			Policies  *struct {
				Members []struct {
					ARN string `xml:"PolicyArn"`
				} `xml:"member"`
			} `xml:"AttachedPolicies"`
		} `xml:"ListAttachedRolePoliciesResult"`
	}
	if xml.Unmarshal(raw, &reply) != nil || reply.Result.Truncated == nil || *reply.Result.Truncated || reply.Result.Policies == nil {
		return false, fmt.Errorf("ACCESS-0004: missing or incomplete IAM policy list. Verify read access and pagination")
	}
	found := false
	for _, member := range reply.Result.Policies.Members {
		if member.ARN == "" {
			return false, fmt.Errorf("ACCESS-0004: incomplete policy entry. Check the IAM response")
		}
		found = found || member.ARN == target
	}
	return found, nil
}

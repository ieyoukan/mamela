package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// The actual WASI programs run through the controller against loopback HTTP
// servers. No cloud, cluster, credential store or local packages are touched.
func TestApprovedAccessProviders(t *testing.T) {
	l := newKVLab(t)
	var iam, acl atomic.Int32
	const policy = "arn:aws:iam::111122223333:policy/mamela-app-example"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		f := r.PostForm
		switch {
		case r.Method == "POST" && strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") && r.URL.Path == "/" && f.Get("Version") == "2010-05-08" && f.Get("RoleName") == "mamela-app-example":
			switch f.Get("Action") {
			case "ListAttachedRolePolicies":
				member := ""
				if iam.Load() > 0 {
					member = "<member><PolicyArn>" + policy + "</PolicyArn></member>"
				}
				fmt.Fprintf(w, "<ListAttachedRolePoliciesResponse><ListAttachedRolePoliciesResult><AttachedPolicies>%s</AttachedPolicies><IsTruncated>false</IsTruncated></ListAttachedRolePoliciesResult></ListAttachedRolePoliciesResponse>", member)
				return
			case "AttachRolePolicy":
				if len(f) == 4 && f.Get("PolicyArn") == policy {
					iam.Add(1)
					fmt.Fprint(w, "<AttachRolePolicyResponse/>")
					return
				}
			}
		case r.URL.Path == "/api2/json/access/acl" && r.Header.Get("Authorization") == "PVEAPIToken=controller@pve!example=s3cret":
			if r.Method == "GET" {
				if acl.Load() == 0 {
					fmt.Fprint(w, `{"data":[]}`)
				} else {
					fmt.Fprint(w, `{"data":[{"type":"user","ugid":"mamela-app-example@pve","path":"/pool/mamela-example","roleid":"PVEAuditor","propagate":0}]}`)
				}
				return
			}
			if r.Method == "PUT" && len(f) == 4 && f.Get("users") == "mamela-app-example@pve" && f.Get("path") == "/pool/mamela-example" && f.Get("roles") == "PVEAuditor" && f.Get("propagate") == "0" {
				acl.Add(1)
				fmt.Fprint(w, `{"data":null}`)
				return
			}
		}
		t.Errorf("unexpected request %s %s %v", r.Method, r.URL.Path, f)
		w.WriteHeader(400)
	}))
	defer srv.Close()
	config := fmt.Sprintf(`[provider.iam-grant]
api_url = "%[1]s"
token_file = "token"
auth = "aws-sigv4"
region = "us-east-1"
service = "iam"
token_id = "example"
catalog = "pome:iam"
[provider.iam-grant.guard]
controller = "controller"
allow = [{principal="mamela-app-example",target="%[2]s"}]
[provider.pool-grant]
api_url = "%[1]s/api2/json"
auth = "proxmox"
token_id = "controller@pve!example"
token_file = "token"
catalog = "pome:acl"
[provider.pool-grant.guard]
controller = "controller@pve"
allow = [{principal="mamela-app-example@pve",target="/pool/mamela-example"}]
`, srv.URL, policy)
	if err := os.WriteFile(l.providers, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(l.repo, "examples/access")
	digest, out := l.plan(dir)
	if digest == "" || iam.Load()+acl.Load() != 0 {
		t.Fatal(out)
	}
	if code, out := l.apply(digest); !strings.Contains(out, "needs-approval") || iam.Load()+acl.Load() != 0 {
		t.Fatalf("unapproved %d %s", code, out)
	}
	if code, out := l.approve(digest); code != 0 {
		t.Fatal(out)
	}
	// The operator may narrow access between planning and applying.
	restricted := strings.Replace(config, "/pool/mamela-example", "/pool/mamela-other", 1)
	if err := os.WriteFile(l.providers, []byte(restricted), 0600); err != nil {
		t.Fatal(err)
	}
	if code, out := l.apply(digest); code == 0 || iam.Load()+acl.Load() != 0 {
		t.Fatalf("guard allowed a changed target: %d %s", code, out)
	}
	if err := os.WriteFile(l.providers, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if code, out := l.apply(digest); code != 0 || iam.Load() != 1 || acl.Load() != 1 {
		t.Fatalf("approved %d %s", code, out)
	}
	if _, out := l.plan(dir); !strings.Contains(out, "2 in sync") || iam.Load() != 1 || acl.Load() != 1 {
		t.Fatalf("did not converge: %s", out)
	}
}

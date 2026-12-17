// Package accessprovider implements two independent, additive grant providers.
// Neither provider creates identities, defines policies or removes permissions.
package accessprovider

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"reflect"
	"strings"

	"github.com/ieyoukan/mamela/provider/kit"
	"github.com/ieyoukan/mamela/provider/protocol"
	"github.com/ieyoukan/mamela/provider/sdk"
)

// Grant relates an existing application identity to one reviewed target.
type Grant struct {
	Principal string `json:"principal" doc:"application principal, never the controller"`
	Target    string `json:"target" doc:"reviewed policy ARN or pool path"`
}

type adapter struct {
	name, api, readPermission, permission, readScope string
	kind                                             protocol.ResourceKind
	op                                               protocol.Op
	read, write                                      protocol.Call
	principalKey, targetKey                          string
	valid                                            func(Grant) bool
	present                                          func(*kit.Client, Grant) (bool, error)
	resources                                        []protocol.Resource
}

type Provider struct {
	*kit.Provider
	adapter adapter
}

func newProvider(k adapter) *Provider {
	return &Provider{adapter: k, Provider: &kit.Provider{Name: k.name, Version: "0.1.0", API: k.api,
		ObserveNeeds: []protocol.Need{{Capability: k.readPermission, Target: protocol.Target{Type: "access", Ref: k.readScope}, Always: true}},
		Kinds:        []kit.Kind{k}, AfterSend: k.confirm, GuardFunc: k.guard, GuardCalls: []protocol.Call{k.read}}}
}

// The APIs do not tag relationships. Only inspect explicitly declared
// tuples, and leave ownership to the host's exact creation record.
func (p *Provider) Observe(ctx context.Context, h *sdk.Host, in protocol.ObserveParams) (protocol.ObserveResult, error) {
	cp, k := *p.Provider, p.adapter
	k.resources = in.Resources
	cp.Kinds = []kit.Kind{k}
	return cp.Observe(ctx, h, in)
}

func (k adapter) Kind() protocol.ResourceKind { return k.kind }
func (k adapter) Spec() any                   { return Grant{} }
func (k adapter) Reads() []protocol.Call      { return []protocol.Call{k.read} }
func (k adapter) Operations() []protocol.Operation {
	needs := []protocol.Need{{Capability: k.permission, Target: protocol.Target{Type: "access", Ref: "{target}"}, Object: "{principal}", Always: true}}
	return []protocol.Operation{kit.Op(k.op, needs, k.write)}
}

func (k adapter) ids(g Grant) map[string]string {
	return map[string]string{k.principalKey: g.Principal, k.targetKey: g.Target}
}
func (k adapter) request(g Grant) protocol.Approved {
	return kit.Request(k.write, map[string][]string{k.principalKey: {g.Principal}, k.targetKey: {g.Target}})
}
func (k adapter) grant(r protocol.Resource) (Grant, error) {
	var g Grant
	if r.Kind != k.kind || json.Unmarshal(r.Spec, &g, json.RejectUnknownMembers(true)) != nil || !k.valid(g) {
		return Grant{}, fmt.Errorf("ACCESS-0001: %s is outside the supported application namespace. Check the principal and target", r.ID)
	}
	return g, nil
}
func (k adapter) List(c *kit.Client) ([]kit.Object, error) {
	var out []kit.Object
	seen := map[Grant]bool{}
	for _, r := range k.resources {
		g, err := k.grant(r)
		if err != nil {
			return nil, err
		}
		if seen[g] {
			return nil, fmt.Errorf("ACCESS-0001: duplicate grant at %s. Declare each relationship once", r.ID)
		}
		seen[g] = true
		exists, err := k.present(c, g)
		if err != nil {
			return nil, err
		}
		if exists {
			out = append(out, kit.Object{Name: r.Name, IDs: k.ids(g), Version: "present", State: g})
		}
	}
	return out, nil
}
func (k adapter) Diff(d kit.Desired) ([]protocol.Change, error) {
	g, err := k.grant(d.Resource)
	if err != nil {
		return nil, err
	}
	if d.Observed.Exists {
		if !maps.Equal(k.ids(g), d.Observed.IDs) {
			return nil, fmt.Errorf("ACCESS-0001: existing grant differs. Review ownership and use a new name")
		}
		return nil, nil
	}
	return []protocol.Change{{Resource: d.Resource.ID, Kind: k.kind, Op: k.op, IDs: k.ids(g),
		Reasons:  []string{fmt.Sprintf("missing %s for %s on %s", k.permission, g.Principal, g.Target)},
		Requests: []protocol.Approved{k.request(g)}}}, nil
}
func (k adapter) check(ch protocol.Change) (Grant, error) {
	g := Grant{Principal: ch.IDs[k.principalKey], Target: ch.IDs[k.targetKey]}
	if !k.valid(g) || ch.Kind != k.kind || ch.Op != k.op || !maps.Equal(k.ids(g), ch.IDs) || len(ch.Requests) != 1 || !reflect.DeepEqual(ch.Requests[0], k.request(g)) {
		return Grant{}, fmt.Errorf("ACCESS-0002: unexpected grant request. Check the pinned provider and plan again")
	}
	return g, nil
}
func (k adapter) Done(c *kit.Client, ch protocol.Change, a protocol.Approved) (bool, error) {
	g, err := k.check(ch)
	if err != nil {
		return false, err
	}
	if !reflect.DeepEqual(a, k.request(g)) {
		return false, fmt.Errorf("ACCESS-0002: approved request differs. Plan again")
	}
	return k.present(c, g)
}

// An HTTP success may precede visibility. Never send a second write
// here. Lookup can re-observe a delayed or interrupted operation.
func (k adapter) confirm(c *kit.Client, ch protocol.Change, a protocol.Approved, _ []byte) error {
	ok, err := k.Done(c, ch, a)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("ACCESS-0004: %s is unconfirmed. Observe again before retrying", ch.Resource)
	}
	return nil
}

// In addition to host-side catalog values and parameter binding, require
// an operator-reviewed pair. Independent lists would permit their product.
func (k adapter) guard(_ *kit.Client, p protocol.GuardParams) (protocol.GuardResult, error) {
	var s struct {
		Controller string  `json:"controller"`
		Allow      []Grant `json:"allow"`
	}
	var out protocol.GuardResult
	if json.Unmarshal(p.Settings, &s, json.RejectUnknownMembers(true)) != nil || strings.TrimSpace(s.Controller) == "" || s.Controller != strings.TrimSpace(s.Controller) || strings.ContainsAny(s.Controller, "!/:") || len(s.Allow) == 0 {
		return out, fmt.Errorf("ACCESS-0003: set the controller principal and exact allowed grants in [provider.%s.guard]", k.name)
	}
	allow := map[Grant]bool{}
	for _, g := range s.Allow {
		if !k.valid(g) || strings.EqualFold(g.Principal, s.Controller) || allow[g] {
			return out, fmt.Errorf("ACCESS-0003: invalid, duplicate or controller grant. Review the independent operator allowlist")
		}
		allow[g] = true
	}
	for _, ch := range p.Changes {
		g, err := k.check(ch)
		if err != nil {
			return out, err
		}
		if !allow[g] {
			return out, fmt.Errorf("ACCESS-0003: %s is outside the operator allowlist. Request independent review", ch.Resource)
		}

	}
	return out, nil
}

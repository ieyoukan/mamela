package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/ieyoukan/mamela/internal/caps"
	"github.com/ieyoukan/mamela/internal/provider/spec"
)

// renderReview groups the controller's own lock lines, including explicit-only
// and standing grants. Never infer what a credential is actually allowed to do.
func renderReview(w io.Writer, d CheckResult, resource string) error {
	if d.Lock == nil || d.Lock.State != "exact" {
		return told{fmt.Sprintf("MAM-CAPS-0203: review requires an exact %s. Run mamela caps --check %s and review the differences", caps.Name, shellQuote(d.Pome))}
	}
	type operation struct{ provider, id, op string }
	var operations []caps.Item
	var reads, orders []string
	needs := make(map[operation][]string)
	// Items are already sorted by section and line. Keep their order and
	// include observation and ordering constraints even in a filtered view.
	for _, item := range d.Capabilities {
		switch {
		case item.Section == caps.Order:
			orders = append(orders, item.Line)
		case item.Section == caps.Permission && item.Resource == "":
			reads = append(reads, strings.TrimPrefix(item.Line, "permission observing: "))
		case resource != "" && item.Resource != resource:
			continue
		case item.Section == caps.Operation:
			operations = append(operations, item)
		case item.Section == caps.Action || item.Section == caps.Permission:
			k := operation{item.Provider, item.Resource, item.Op}
			prefix := string(item.Section) + " " + item.Resource + ": " + item.Op + ": "
			needs[k] = append(needs[k], strings.TrimPrefix(item.Line, prefix))
		}
	}
	if resource != "" && len(operations) == 0 {
		return told{fmt.Sprintf("MAM-CAPS-0204: no operations for %q. Use the full resource ID from mamela caps %s", resource, shellQuote(d.Pome))}
	}

	fmt.Fprintf(w, "%s  %s  lock=exact\n", d.Pome, d.Graph)
	fmt.Fprintln(w, "Possible operations. Check plan for changes and verify effective access separately.")
	fmt.Fprintln(w, "Targets in braces are unresolved.")
	if len(reads) > 0 {
		fmt.Fprintln(w, "Observation")
		for _, read := range reads {
			fmt.Fprintln(w, "  "+read)
		}
	}
	var previous string
	for _, item := range operations {
		if item.Resource != previous {
			fmt.Fprintf(w, "\n%s  [%s]\n", item.Resource, item.Provider)
			previous = item.Resource
		}
		fmt.Fprintln(w, "  "+strings.TrimPrefix(item.Line, "operation "+item.Resource+": "))
		for _, need := range needs[operation{item.Provider, item.Resource, item.Op}] {
			fmt.Fprintln(w, "    "+need)
		}
	}
	unsupported := false
	for _, req := range d.Requirements {
		if req.Support != spec.Unsupported || (resource != "" && resource != req.Resource) {
			continue
		}
		if !unsupported {
			fmt.Fprintln(w, "\nUnsupported by the provider")
			unsupported = true
		}
		fmt.Fprintf(w, "  %s  %s (%s)\n    %s\n", req.Provider, req.Op, req.Resource, req.Why)
	}
	if len(orders) > 0 {
		fmt.Fprintln(w, "\nExecution order")
		for _, order := range orders {
			fmt.Fprintln(w, "  "+order)
		}
	}
	return nil
}

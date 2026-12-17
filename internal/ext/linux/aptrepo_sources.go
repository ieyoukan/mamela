package linux

import (
	_ "embed"
	"strings"
	"text/template"
)

// Generated from pome/apt/src/deb822.emel at development time. TestAptSourcesTemplate
// checks the embedded bytes against the pinned WASM build. Only these bytes are
// parsed as template syntax, never a declaration, a report or a revision.
//
//go:embed apt.sources.tmpl
var aptSourcesTemplate string

var aptSources = template.Must(template.New("apt.sources").Parse(aptSourcesTemplate))

// AptSources renders the same desired file for the plan and mamelet. Both check
// aptRepoProblems first. Values cannot contain spaces, newlines or control characters.
func AptSources(s AptRepoSpec, keyPath string) string {
	data := struct {
		Name, URIs, Suites, Components, Architectures, KeyPath string
	}{
		Name: s.Name, URIs: strings.Join(s.URIs, " "), Suites: strings.Join(s.Suites, " "),
		Components: strings.Join(s.Components, " "), Architectures: strings.Join(s.Architectures, " "),
		KeyPath: keyPath,
	}
	var b strings.Builder
	if err := aptSources.Execute(&b, data); err != nil {
		panic(err) // fixed template and type, infallible writer
	}
	return b.String()
}

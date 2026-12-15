package evaluate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const requiredTestVM = `schema = "mamela-require/v1"
[[require]]
provider = "test"
kind = "TestVM"
names = ["web"]
fields = ["enabled", "size"]
node_kinds = ["NodeService"]
`

func TestRequirements(t *testing.T) {
	e := &Evaluator{}
	raw := string(pomeOutput("", ""))
	complete := strings.Replace(raw, `"spec":{}`, `"spec":{"enabled":false,"size":0}`, 1)
	decode := func(rule, doc string) (string, error) {
		t.Helper()
		dir := pomeDir(t, map[string]string{requirementsFile: rule})
		g, err := e.decode([]byte(doc), dir, nil)
		if err != nil {
			return "", err
		}
		return g.Digest(), nil
	}
	g, err := e.decode([]byte(complete), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if d, err := decode(requiredTestVM, complete); err != nil || d != g.Digest() {
		t.Fatalf("explicit false and zero should pass unchanged: %s %v", d, err)
	}
	for _, tc := range []struct{ rule, doc, part string }{
		{requiredTestVM, raw, "spec.enabled"},
		{requiredTestVM, strings.Replace(complete, "false", `""`, 1), "spec.enabled"},
		{requiredTestVM, strings.Replace(complete, `"provider":"test"`, `"provider":"other"`, 1), "from test"},
		{requiredTestVM, `{"schema":"mamela-graph/v2","resources":[]}`, "TestVM web"},
		{strings.Replace(requiredTestVM, "NodeService", "NodePackage", 1), complete, "NodePackage on TestVM web"},
		{requiredTestVM, strings.Replace(complete, `"resources":[`, `"resources":[{"kind":"TestVM","name":"added","provider":"test","spec":{}},`, 1), "TestVM added spec.enabled"},
	} {
		_, err := decode(tc.rule, tc.doc)
		var ee *Error
		if !errors.As(err, &ee) || ee.Code != CodeRequiredDeclaration || !strings.Contains(err.Error(), tc.part) {
			t.Errorf("expected %q in %v", tc.part, err)
		}
	}
	for _, rule := range []string{
		"", "[", requiredTestVM + "extra = 1\n",
		strings.Replace(requiredTestVM, "/v1", "/v2", 1),
		requiredTestVM + requiredTestVM[strings.Index(requiredTestVM, "[[require]]"):],
		strings.Replace(requiredTestVM, "NodeService", "Typo", 1),
		strings.Repeat(" ", 65537),
		requiredTestVM + `Fields = ["size"]`,
		strings.Replace(requiredTestVM, "require]]", "Require]]", 1),
		strings.Replace(requiredTestVM, "schema =", "Schema =", 1),
		`schema = "mamela-require/v1"
require = [{provider="test", kind="TestVM", names=["web"], fields=["size"], Fields=["enabled"]}]`,
	} {
		_, err := decode(rule, complete)
		var ee *Error
		if !errors.As(err, &ee) || ee.Code != CodeRequirementsInvalid {
			t.Errorf("expected invalid rule: %v", err)
		}
	}
	dir := t.TempDir()
	if err := os.Symlink("missing", filepath.Join(dir, requirementsFile)); err != nil {
		t.Skip(err)
	}
	if _, err := e.decode([]byte(complete), dir, nil); err == nil {
		t.Fatal("accepted a symbolic link")
	}
}

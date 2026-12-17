package evaluate

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ieyoukan/mamela/internal/graph"
)

var updateAptSources = flag.Bool("update-apt-sources", false, "regenerate the reviewed APT sources template")

// The template belongs to the release, never to a declaration. Build only the
// checkout's generator and compare it byte for byte with what Go embeds.
func TestAptSourcesTemplate(t *testing.T) {
	requirePomeCache(t)
	e := testEvaluator(t)
	output, err := e.runPome(t.Context(), filepath.Join("testdata", "apt-sources"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("..", "ext", "linux", "apt.sources.tmpl")
	if *updateAptSources {
		writeFile(t, path, string(output.stdout))
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(output.stdout, want) {
		t.Fatalf("pome/apt and %s differ. Run go test ./internal/evaluate -run '^TestAptSourcesTemplate$' -update-apt-sources and review the diff", path)
	}
}

func TestEvaluateApt(t *testing.T) {
	t.Parallel()
	requirePomeCache(t)
	res, err := testEvaluator(t).EvaluateTwice(t.Context(), filepath.Join("..", "..", "examples", "apt"))
	if err != nil {
		t.Fatal(err)
	}
	const want = "sha256:af4a03e6f72c5e7d652245e6385bd9aa9c9d1b3d1bca91a73fbcb0e2814f7afc"
	if res.Digest != want || len(res.Graph.Resources) != 5 || len(res.Graph.Grants) != 0 {
		t.Fatalf("unexpected APT graph %s: %s", res.Digest, res.Graph.Canonical())
	}
}

// A well-typed recipe can still put invalid strings in the graph. Go must
// reject these before any planner or template sees them.
func TestAptRecipesStillRequireGraphValidation(t *testing.T) {
	t.Parallel()
	requirePomeCache(t)
	e := testEvaluator(t)
	_, err := e.Evaluate(t.Context(), filepath.Join("testdata", "apt-invalid"))
	var invalid *graph.Error
	if !errors.As(err, &invalid) {
		t.Fatalf("expected graph rejection, got %v", err)
	}
	for _, field := range []string{"spec.package", "spec.uris", "spec.origins"} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("no rejection for %s: %v", field, err)
		}
	}
}

package evaluate

import (
	"bytes"
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"testing"
)

// This is test data only, independent of any provider's runtime. Compare
// the two full documents including the subject and the scope. A version
// of this file in a declaration could never be an operator authorization.
func TestGrantExample(t *testing.T) {
	t.Parallel()
	requirePomeCache(t)
	dir := filepath.Join("..", "..", "examples", "grants")
	e := testEvaluator(t)
	expected, err := os.ReadFile(filepath.Join(dir, "reviewed.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := jsontext.Value(expected)
	if err := want.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	reference := append(want, '\n')
	if err := e.VerifyGeneration(t.Context(), dir, reference); err != nil {
		t.Fatal(err)
	}
	changed := bytes.Replace(reference, []byte("s3:PutObject"), []byte("s3:*"), 1)
	if err := e.VerifyGeneration(t.Context(), dir, changed); err == nil {
		t.Fatal("verified an expanded permission")
	}
}

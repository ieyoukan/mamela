// Command grants exports the fixed offline example only after its sandboxed
// generator agrees with the independently reviewed document in the binary.
// It has no API credentials, installation step, or path to the reconciler.
package main

import (
	"context"
	_ "embed"
	"encoding/json/jsontext"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ieyoukan/mamela/internal/evaluate"
)

//go:embed reviewed.json
var reviewed string

func export(ctx context.Context, w io.Writer) error {
	tc, err := evaluate.ToolchainInDir(".tools/bin")
	if err != nil {
		return err
	}
	cache, err := filepath.Abs(".tools/pomes")
	if err != nil {
		return err
	}
	e := evaluate.Evaluator{Toolchain: tc, PomeCache: cache, Limits: evaluate.DefaultLimits}
	expected := jsontext.Value(reviewed)
	if err := expected.Canonicalize(); err != nil {
		return err
	}
	if err := e.VerifyGeneration(ctx, "examples/grants", append(expected, '\n')); err != nil {
		return err
	}
	_, err = io.WriteString(w, reviewed)
	return err
}

func main() {
	if err := export(context.Background(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

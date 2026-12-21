package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"

	"github.com/ieyoukan/mamela/internal/pin"
	"github.com/ieyoukan/mamela/internal/sumfile"
)

// pinClient is the HTTP client of mamela pin (nil: Go's default transport); tests point it at
// their servers.
var pinClient *http.Client

// pinner makes mamela pin's Pinner (tests replace it).
var pinner = func() *pin.Pinner { return &pin.Pinner{Client: pinClient} }

// runPin writes the sha256 of what a declaration downloads into its mamela.sum (docs/design/
// declaration-inputs.md, 2): it is the only command that downloads for a declaration.
func runPin(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mamela pin", flag.ContinueOnError)
	fs.SetOutput(stderr)
	check := fs.Bool("check", false, "only report what "+sumfile.Name+" lacks and what it no longer needs (no network, writes nothing; fails when it lacks something)")
	verify := fs.Bool("verify", false, "download every URL of "+sumfile.Name+" again and compare (writes nothing)")
	dl := fs.Bool("download", false, "download every URL it adds, even a GitHub release's asset whose digest and checksum file agree")
	tf := addToolFlags(fs)
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: mamela pin [--check | --verify | --download] [flags] <pome-dir>\n\n"+
			"Evaluates the declaration, finds the downloads it declares without their sha256 (Mamela.artifact_pinned,\n"+
			"an AptRepo whose key_sha256 is \"\", k3s.server_pinned, k3s.agent_pinned) and writes the sha256 of each one\n"+
			sumfile.Name+" lacks there, without the lines no longer needed.\n"+
			"A GitHub release's asset whose digest (GitHub's) and checksum file (its publisher's) list the same sha256\n"+
			"is not downloaded: that sha256 is written. Anything else is downloaded (https only, at most 512 MiB), and\n"+
			"a release's asset is compared with what the release lists. Evaluating never downloads: commit\n"+
			sumfile.Name+" with the declaration.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 || (*check && *verify) || (*dl && (*check || *verify)) {
		fs.Usage()
		return 2
	}
	dir := fs.Arg(0)
	t, err := tf.find()
	if err != nil {
		return report(stderr, err)
	}
	pins, err := t.evaluator().Pins(ctx, dir)
	if err != nil {
		return report(stderr, err)
	}
	mode := pin.Update
	switch {
	case *check:
		mode = pin.Check
	case *verify:
		mode = pin.Verify
	}
	pr := pinner()
	pr.Download = *dl
	if err := pr.Run(ctx, dir, pins, mode, stdout); err != nil {
		return report(stderr, err)
	}
	return 0
}

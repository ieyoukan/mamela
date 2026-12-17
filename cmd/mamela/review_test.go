package main

import (
	"bytes"
	"encoding/json/v2"
	"strings"
	"testing"
)

const reviewFixture = `{"schema":"mamela-check/v1","pome":"sample","graph":"digest","lock":{"state":"exact"},
"requirements":[{"support":"unsupported","provider":"api","resource":"Guest two","op":"shrink","why":"disk shrink can destroy data"}],
"capabilities":[
 {"section":"permission","line":"permission observing: api Audit on /pool/{pool}"},
 {"section":"order","line":"order example: wait for health"},
 {"section":"operation","provider":"api","resource":"Guest one","op":"stop","line":"operation Guest one: stop"},
 {"section":"permission","provider":"api","resource":"Guest one","op":"stop","line":"permission Guest one: stop: Power on /one"},
 {"section":"operation","provider":"api","resource":"Guest two","op":"stop","line":"operation Guest two: stop (explicit: only mamela act --confirm)"},
 {"section":"permission","provider":"api","resource":"Guest two","op":"stop","line":"permission Guest two: stop: Power on /two"},
 {"section":"action","provider":"api","resource":"Guest two","op":"stop","line":"action Guest two: stop: only if approved"}]}`

func TestReviewResourceFilter(t *testing.T) {
	var out bytes.Buffer
	var d CheckResult
	if err := json.Unmarshal([]byte(reviewFixture), &d); err != nil {
		t.Fatal(err)
	}
	if err := renderReview(&out, d, "Guest two"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"only mamela act --confirm", "Power on /two", "only if approved",
		"Audit on /pool/{pool}", "wait for health", "disk shrink can destroy data"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(out.String(), "Power on /one") {
		t.Fatal("unfiltered operation")
	}
	out.Reset()
	if err := renderReview(&out, d, "Guest one"); err != nil || strings.Contains(out.String(), "shrink") {
		t.Fatal("incorrect unsupported operation filter", err)
	}

	out.Reset()
	if err := renderReview(&out, d, "Guest missing"); err == nil || out.Len() != 0 {
		t.Fatal("unknown resource")
	}
	d.Lock.State = "exceeded"
	if err := renderReview(&out, d, ""); err == nil || out.Len() != 0 {
		t.Fatal("printed a report after lock drift")
	}
}
func TestConflictingReviewFlags(t *testing.T) {
	for _, flags := range [][]string{{"--review", "--json"}, {"--review", "--diff", "HEAD"}, {"--same-as", "HEAD", "--diff", "HEAD"}, {"--resource", "Guest two"}} {
		if code, _, _ := runCLI(append(append([]string{"check"}, flags...), ".")...); code != 2 {
			t.Fatalf("%v: %d", flags, code)
		}
	}
}

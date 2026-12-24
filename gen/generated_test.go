//go:build inputs

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/icearp/disco-aws/gen/hints"
	"github.com/icearp/disco-aws/gen/planner"
)

// The tests of this file need AWS's real files in gen/inputs/. Some of them cannot be
// fetched any more, so they are behind a build tag, and "make generated" runs them. A run
// without the files fails.

// here returns the repository that this package is in.
func here() project { return project{root: "..", services: scope()} }

// TestGeneratedFiles covers "CI proves that nobody edited a generated file" in part 4 of
// "Provider plugin code structure" in the design: the committed files are the ones that the
// generator writes, and no other plans file is there.
func TestGeneratedFiles(t *testing.T) {
	t.Parallel()

	files, err := here().generate(t.Context())
	if err != nil {
		t.Fatalf("generate gave the error %v", err)
	}
	for _, one := range files {
		text, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(one.path)))
		if err != nil || !bytes.Equal(text, one.text) {
			t.Errorf("%s is not what the generator writes (error: %v). Run \"go run ./gen\" and commit the result", one.path, err)
		}
	}
	if stale, err := here().stale(files); err != nil || len(stale) > 0 {
		t.Errorf("the generator does not write %q (error: %v), want no such file", stale, err)
	}
}

// TestEveryHintIsNeeded covers "The test that every hint changes a plan" in part 5 of the
// same part of the design. It leaves each hint out in turn. A hint is needed where that
// changes a plan or the report on one, or stops the generator.
func TestEveryHintIsNeeded(t *testing.T) {
	t.Parallel()

	in, err := here().inputs(t.Context())
	if err != nil {
		t.Fatalf("read the inputs: %v", err)
	}
	all := in.Hints
	want := outcome(t, in)
	if want == nil {
		t.Fatal("the generator stops with every hint in place, so there is nothing to compare with")
	}
	for i, hint := range all {
		in.Hints = slices.Delete(slices.Clone(all), i, i+1)
		if bytes.Equal(outcome(t, in), want) {
			t.Errorf("without the hint %s for %s nothing changes. Remove it", hint.Kind, hint.Target)
		}
	}
}

// outcome returns the plans and the report as text, or nil where the generator stops. It
// leaves out the report's list of hints, which changes with each hint.
func outcome(t *testing.T, in planner.Inputs) []byte {
	t.Helper()

	plans, report, err := planner.Run(in)
	if err != nil {
		return nil
	}
	report.Hints = nil
	text, err := asJSON([]any{plans, report})
	if err != nil {
		t.Fatalf("write the plans: %v", err)
	}
	return text
}

// TestTheIdleHintIsFound proves that [TestEveryHintIsNeeded] can fail: a hint that says what
// the rules find by themselves changes nothing.
func TestTheIdleHintIsFound(t *testing.T) {
	t.Parallel()

	in, err := here().inputs(t.Context())
	if err != nil {
		t.Fatalf("read the inputs: %v", err)
	}
	want := outcome(t, in)
	in.Hints = append(slices.Clone(in.Hints), hints.Hint{Kind: hints.IamResource, Target: "AWS::EC2::VPC", Value: []byte(`"vpc"`)})
	if want == nil || !bytes.Equal(outcome(t, in), want) {
		t.Error("a hint that repeats what a rule finds changes the plans, want no change")
	}
}

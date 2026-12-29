package planner_test

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/icearp/disco-aws/gen/hints"
	"github.com/icearp/disco-aws/gen/planner"
	"github.com/icearp/disco-aws/internal/plan"
)

// covered returns inputs, plans and a report that account for each type of the service Zoo.
func covered() (planner.Inputs, []plan.Plan, planner.Report) {
	in := planner.Inputs{
		Services: []planner.Service{{Namespace: "AWS::Zoo::", Prefix: "zoo"}},
		TypeList: "a made-up list",
		Types:    []string{"AWS::Farm::Cow", "AWS::Zoo::Bar", "AWS::Zoo::Cage", "AWS::Zoo::CageIn", "AWS::Zoo::CageOut", "AWS::Zoo::Lock", "AWS::Zoo::Ticket"},
		Hints:    []hints.Hint{{Kind: "a", Target: "b"}, {Kind: "c", Target: "d"}},
		Denied:   []hints.Denied{{Operation: "zoo:ListKeys"}, {Operation: "zoo:GetKey"}, {Operation: "zoo:GetKey"}},
	}
	plans := []plan.Plan{{Type: "AWS::Zoo::Cage"}, {Type: "AWS::Zoo::CageRule", Merges: []string{"AWS::Zoo::CageIn", "AWS::Zoo::CageOut"}}}
	report := planner.Report{
		Parts: map[string]planner.Part{"AWS::Zoo::Lock": {Of: "AWS::Zoo::Cage"}, "AWS::Zoo::Bar": {Of: "AWS::Zoo::Lock"}},
		Gaps:  map[string]string{"AWS::Zoo::Ticket": "no call lists it"},
	}
	return in, plans, report
}

// TestCover covers "Two parts for coverage and doctor" and "The report" in the design: each
// type of the list is in the catalog, in a type of the catalog, or a gap with its reason.
func TestCover(t *testing.T) {
	t.Parallel()

	in, plans, report := covered()
	got, err := planner.Cover(in, plans, report)
	if err != nil {
		t.Fatalf("Cover gave the error %v", err)
	}
	if got.List != in.TypeList || !slices.Equal(got.Types, in.Types) || got.Hints != 2 {
		t.Errorf("Cover gave the list %q with %q and %d hints", got.List, got.Types, got.Hints)
	}
	// A part of a part is in the type that has a plan.
	want := map[string]string{"AWS::Zoo::Bar": "AWS::Zoo::Cage", "AWS::Zoo::Lock": "AWS::Zoo::Cage", "AWS::Zoo::CageIn": "AWS::Zoo::CageRule", "AWS::Zoo::CageOut": "AWS::Zoo::CageRule"}
	if !maps.Equal(got.FoundIn, want) {
		t.Errorf("Cover found %q, want %q", got.FoundIn, want)
	}
	if !maps.Equal(got.Gaps, report.Gaps) {
		t.Errorf("Cover gave the gaps %q, want %q", got.Gaps, report.Gaps)
	}
	if want := []string{"zoo:GetKey", "zoo:ListKeys"}; !slices.Equal(got.LeftOut, want) {
		t.Errorf("Cover left out %q, want %q", got.LeftOut, want)
	}
}

// TestCoverOfATypeWithNoAccount covers a type of a planned service that a rule dropped with no
// word of it. One of a service that is not planned needs no reason.
func TestCoverOfATypeWithNoAccount(t *testing.T) {
	t.Parallel()

	in, plans, report := covered()
	delete(report.Gaps, "AWS::Zoo::Ticket")
	if got, err := planner.Cover(in, plans, report); !errors.Is(err, planner.ErrNotAccounted) {
		t.Errorf("Cover gave %+v and the error %v, want ErrNotAccounted", got, err)
	}
}

package planner_test

import (
	"encoding/json/jsontext"
	"slices"
	"testing"

	"github.com/icearp/disco-aws/gen/hints"
	"github.com/icearp/disco-aws/gen/planner"
	"github.com/icearp/disco-aws/gen/published"
	"github.com/icearp/disco-aws/gen/smithy"
	"github.com/icearp/disco-aws/internal/plan"
)

// oneOf returns a member that is text of an enumeration.
func oneOf(name string, values ...string) smithy.Member {
	return of(name, &smithy.Shape{Kind: smithy.String, Enum: values})
}

// value returns a JSON value.
func value(text string) []jsontext.Value { return []jsontext.Value{jsontext.Value(text)} }

// TestListInputs covers the bindings of a list call in "Part 2: the generator's stages" of
// the design: where each required input of the call that lists the bars of a cage comes
// from.
func TestListInputs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input smithy.Member

		// cage are the members of a listed cage, and actsOn is the resource that the Service
		// Reference has for the call.
		cage   []smithy.Member
		actsOn string

		kind  hints.Kind
		value any

		want plan.Binding
	}{
		{name: "TheParentsMemberOfThatName", input: text("CageId"), cage: members(arn(), text("CageId")), want: plan.Binding{From: plan.FromParent, Type: "AWS::Zoo::Cage", Path: "CageId"}},
		{name: "TheParentsMemberWithoutItsNoun", input: text("CageId"), cage: members(arn(), text("Id")), want: plan.Binding{From: plan.FromParent, Type: "AWS::Zoo::Cage", Path: "Id"}},
		{
			name: "TheParentThatTheCallActsOn", input: text("Id"), cage: members(arn(), text("Id")), actsOn: "cage",
			want: plan.Binding{From: plan.FromParent, Type: "AWS::Zoo::Cage", Path: "Id"},
		},
		{
			name: "AHintedOtherName", input: text("CageId"), cage: members(arn(), text("Number")), kind: hints.FieldFor, value: "Number",
			want: plan.Binding{From: plan.FromParent, Type: "AWS::Zoo::Cage", Path: "Number"},
		},
		{
			name: "TheResourceIdOfAnyParent", input: text("ResourceArn"), cage: members(arn()), actsOn: "cage",
			want: plan.Binding{From: plan.FromParents, Parents: []plan.Parent{{Type: "AWS::Zoo::Cage"}}},
		},
		{name: "TheAccount", input: text("AccountId"), cage: members(arn()), want: plan.Binding{From: plan.FromScanUnit, Path: "Account"}},
		{name: "EachValue", input: oneOf("Metal", "iron", "steel"), cage: members(arn()), want: plan.Binding{From: plan.FromEachValue, Values: append(value(`"iron"`), value(`"steel"`)...)}},
		{
			name: "AHintedValue", input: text("Kind"), cage: members(arn()), kind: hints.ListInputValue, value: map[string]any{"Kind": "own"},
			want: plan.Binding{From: plan.FromValue, Values: value(`"own"`)},
		},
		{
			name: "HintedSets", input: text("Kind"), cage: members(arn()), kind: hints.ListInputValue, value: []map[string]any{{"Kind": "own"}, {}},
			want: plan.Binding{From: plan.FromEachSet, Values: append(value(`"own"`), value(`null`)...)},
		},
		{
			name: "AHintedFactOfTheScanUnit", input: text("Kind"), cage: members(arn()), kind: hints.ListInputFromScanUnit, value: map[string]string{"Kind": "Region"},
			want: plan.Binding{From: plan.FromScanUnit, Path: "Region"},
		},
		{
			name: "AHintedCall", input: text("Kind"), cage: members(arn()), kind: hints.ListInputFromCall, value: map[string]hints.Source{"Kind": {Operation: "ListKinds", Path: "Name"}},
			want: plan.Binding{From: plan.FromCall, Path: "Name", Call: &plan.List{Service: "zoo", Operation: "ListKinds", Action: "zoo:ListKinds", Items: []string{"Kinds"}}},
		},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			in := zoo(
				[]published.Schema{schema("Cage", "ListCages", ""), schema("Bar", "ListBars", "")},
				operation("ListCages", nil, members(listOf("Cages", one.cage...))), operation("ListKinds", nil, members(listOf("Kinds", text("Name")))),
				operation("ListBars", members(needs(one.input)), members(listOf("Bars", arn()))),
			)
			actsOn(in, "ListBars", one.actsOn)
			if one.kind == hints.FieldFor {
				addHint(t, &in, one.kind, "zoo:"+one.input.Name, one.value)
			} else if one.kind != "" {
				addHint(t, &in, one.kind, "AWS::Zoo::Bar", one.value)
			}
			plans, _ := run(t, in)
			same(t, "the inputs", plans["Bar"].List.Inputs, map[string]plan.Binding{one.input.Name: one.want})
		})
	}
}

// TestListInputWithNoSource covers "The generator stops with an error" of the design: an
// input that no rule binds is a miss, and a hint that names what is not there is refused.
func TestListInputWithNoSource(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		kind  hints.Kind
		value any
		want  error
	}{
		{name: "NoRule", want: planner.ErrMiss},
		{name: "AnUnknownFact", kind: hints.ListInputFromScanUnit, value: map[string]string{"Kind": "Weather"}, want: planner.ErrHint},
		{name: "AnUnknownInput", kind: hints.ListInputValue, value: map[string]any{"Kind": "own", "Other": 1}, want: planner.ErrHint},
		{name: "AnUnknownMember", kind: hints.ListInputFromCall, value: map[string]hints.Source{"Kind": {Operation: "ListFoods", Path: "Taste"}}, want: planner.ErrHint},
		{name: "ACallWithUnlikeLists", kind: hints.ListInputFromCall, value: map[string]hints.Source{"Kind": {Operation: "ListTwo", Path: "Name"}}, want: planner.ErrMiss},
		{name: "AnUnknownCall", kind: hints.ListInputFromCall, value: map[string]hints.Source{"Kind": {Operation: "ListKinds", Path: "Name"}}, want: planner.ErrHint},
	}
	two := operation("ListTwo", nil, members(listOf("Foods", text("Name")), listOf("Drinks", text("Size"))))
	two.Items = []string{"Foods"}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			in := zoo(
				[]published.Schema{schema("Bar", "ListBars", "")}, operation("ListBars", members(needs(text("Kind"))), members(listOf("Bars", arn()))),
				operation("ListFoods", nil, members(listOf("Foods", text("Name")))), two,
			)
			if one.kind != "" {
				addHint(t, &in, one.kind, "AWS::Zoo::Bar", one.value)
			}
			refused(t, in, one.want)
		})
	}
}

// TestAParentThatWasListedWithTheInput covers the fallback of the design for a parent whose
// items lack the value: the parent was itself listed with it, as a layer version is with
// the name of its layer.
func TestAParentThatWasListedWithTheInput(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", ""), schema("CageRule", "ListCageRules", "")},
		operation("ListHouses", nil, members(listOf("Houses", text("House")))),
		operation("ListCages", members(needs(text("House"))), members(listOf("Cages", arn()))),
		operation("ListCageRules", members(needs(text("House"))), members(listOf("Rules", arn()))),
	)
	actsOn(in, "ListCageRules", "cage")
	addHint(t, &in, hints.ListInputFromCall, "AWS::Zoo::Cage", map[string]hints.Source{"House": {Operation: "ListHouses", Path: "House"}})
	plans, _ := run(t, in)
	same(t, "the inputs", plans["CageRule"].List.Inputs, map[string]plan.Binding{
		"House": {From: plan.FromParent, Type: "AWS::Zoo::Cage", Parameter: "House"},
	})
}

// TestAGap covers "a known gap" of the design: a type whose list call is about a resource of
// a service that is not scanned is not planned, and the report says why.
func TestAGap(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", ""), schema("Bar", "ListBars", "")},
		operation("ListCages", nil, members(listOf("Cages", arn()))),
		operation("ListBars", members(needs(text("Farm"))), members(listOf("Bars", arn()))),
	)
	actsOn(in, "ListBars", "farm")
	in.References[0].Formats["farm"] = []string{"arn:${Partition}:country:${Region}:${Account}:farm/${Farm}"}
	plans, report := run(t, in)
	if _, has := plans["Bar"]; has || report.Gaps["AWS::Zoo::Bar"] == "" {
		t.Errorf("the type has a plan: %t, and the gap %q, want no plan and a gap", has, report.Gaps["AWS::Zoo::Bar"])
	}
}

// TestParentsThatCannotComeFirst covers "Which unit waits for which" and "Order and cycles" in
// part 6 of the design: the generator stops on a child whose parent is listed in another
// scope, and on types that wait for each other.
func TestParentsThatCannotComeFirst(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", ""), schema("CageDoor", "ListCageDoors", "")},
		operation("ListCages", nil, members(listOf("Cages", arn(), text("CageId")))),
		operation("ListCageDoors", members(needs(text("CageId"))), members(listOf("Doors", arn()))),
	)
	actsOn(in, "ListCageDoors", "cage")
	run(t, in)
	addHint(t, &in, hints.CallRegion, "AWS::Zoo::CageDoor", "us-west-2")
	refused(t, in, planner.ErrMiss)

	in = zoo(
		[]published.Schema{schema("Cage", "ListCages", ""), schema("Door", "ListDoors", "")},
		operation("ListCages", members(needs(text("DoorId"))), members(listOf("Cages", arn(), text("CageId")))),
		operation("ListDoors", members(needs(text("CageId"))), members(listOf("Doors", arn(), text("DoorId")))),
	)
	actsOn(in, "ListCages", "door")
	actsOn(in, "ListDoors", "cage")
	refused(t, in, planner.ErrMiss)
}

// TestAReadByIdInAnotherScope covers the same for a type that is listed in each Region and reads
// by ID what a type that is listed once in an account names.
func TestAReadByIdInAnotherScope(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Film", "ListFilms", ""), schema("Cage", "ListCages", "")},
		operation("ListFilms", members(texts("Owners"), texts("FilmIds")), members(listOf("Films", text("FilmId")))),
		operation("ListCages", nil, members(listOf("Cages", arn(), text("FilmId")))),
	)
	format(in, "film", "film/${FilmId}")
	addHint(t, &in, hints.ListInputValue, "AWS::Zoo::Film", map[string]any{"Owners": []string{"self"}})
	run(t, in)
	addHint(t, &in, hints.CallRegion, "AWS::Zoo::Cage", "us-west-2")
	refused(t, in, planner.ErrMiss)
}

// TestAParentThatIsAGap covers "The generator stops with an error" of the design: a type
// under a parent that is not listed would never have a resource, so it is a miss.
func TestAParentThatIsAGap(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Bar", "ListBars", ""), schema("BarStool", "ListBarStools", "")},
		operation("ListBars", members(needs(text("Farm"))), members(listOf("Bars", arn(), text("BarId")))),
		operation("ListBarStools", members(needs(text("BarId"))), members(listOf("Stools", arn()))),
	)
	actsOn(in, "ListBars", "farm")
	actsOn(in, "ListBarStools", "bar")
	in.References[0].Formats["farm"] = []string{"arn:${Partition}:country:${Region}:${Account}:farm/${Farm}"}
	refused(t, in, planner.ErrMiss)
}

// TestAReadThatNamesOnlyTheParent covers rule 1 below the generation table of the design, "A
// read must name the listed item": with no input for the item, every resource under one
// parent would get the same answer.
func TestAReadThatNamesOnlyTheParent(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		lists, reads string
		optional     string
		refused      bool
	}{
		{name: "TheSameInput", lists: "CageId", reads: "CageId", refused: true},
		{name: "TheItemsCopyOfIt", lists: "CageName", reads: "CageId", refused: true},
		{name: "OnlyTheAccount", lists: "CageId", reads: "AccountId", refused: true},
		{name: "TheItemsCopyOfTheParentsName", lists: "CageId", reads: "CageName", refused: true},
		{name: "TheParentAndItsNameWhereItCan", lists: "CageId", reads: "CageId", optional: "CageName", refused: true},
		{name: "TheParentAndAStateWhereItCan", lists: "CageId", reads: "CageId", optional: "State", refused: true},
		{name: "TheParentAndASwitchWhereItCan", lists: "CageId", reads: "CageId", optional: "Open", refused: true},
		{name: "TheParentAndTheNumberWhereItCan", lists: "CageId", reads: "CageId", optional: "Number"},
		{name: "TheItemsOwnName", lists: "CageId", reads: "Number"},
	}
	state, isOpen := of("State", &smithy.Shape{Kind: smithy.String, Enum: []string{"new", "old"}}), of("Open", &smithy.Shape{Kind: smithy.Boolean})
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			in := zoo(
				[]published.Schema{schema("Cage", "ListCages", ""), schema("CageDoor", "ListCageDoors", "GetWeather")},
				operation("ListCages", nil, members(listOf("Cages", arn(), text("CageId")))),
				operation("ListCageDoors", members(needs(text(one.lists))), members(listOf("Doors", arn(), text("CageId"), text("CageName"), text("Number"), state, isOpen))),
				operation("GetWeather", members(needs(text(one.reads))), members(text("Weather"))),
			)
			if one.optional != "" {
				weather := in.Models[0].Operations[2]
				weather.Input = structure(append(slices.Clone(weather.Input.Members), text(one.optional))...)
			}
			actsOn(in, "ListCageDoors", "cage")
			if one.lists == "CageName" {
				addHint(t, &in, hints.FieldFor, "AWS::Zoo::CageDoor:CageName", "CageId")
			}
			if one.refused {
				refused(t, in, planner.ErrMiss)
				return
			}
			run(t, in)
		})
	}
}

// TestReadInputs covers the bindings of a read in the design: where the required input of
// GetCage comes from.
func TestReadInputs(t *testing.T) {
	t.Parallel()

	withPattern := func(name, pattern string) smithy.Member {
		return of(name, &smithy.Shape{Kind: smithy.String, Pattern: pattern})
	}
	cases := []struct {
		name  string
		input smithy.Member
		item  []smithy.Member

		kind   hints.Kind
		target string
		value  any

		want plan.Binding
	}{
		{name: "TheItemsMemberOfThatName", input: text("cageId"), item: members(arn(), text("CageId")), want: plan.Binding{From: plan.FromItem, Path: "CageId"}},
		{name: "WithItsPattern", input: withPattern("CageId", "^[a-z]+$"), item: members(arn(), text("CageId")), want: plan.Binding{From: plan.FromItem, Path: "CageId", Pattern: "^[a-z]+$"}},
		{name: "WithAPatternThatGoCannotRead", input: withPattern("CageId", "^(?!x)$"), item: members(arn(), text("CageId")), want: plan.Binding{From: plan.FromItem, Path: "CageId"}},
		{name: "TheItemsMemberWithoutTheNoun", input: text("CageId"), item: members(arn(), text("Id")), want: plan.Binding{From: plan.FromItem, Path: "Id"}},
		{
			name: "AHintedOtherName", input: text("CageId"), item: members(arn(), text("Number")), kind: hints.FieldFor, target: "AWS::Zoo::Cage:CageId", value: "Number",
			want: plan.Binding{From: plan.FromItem, Path: "Number"},
		},
		{name: "TheAccount", input: text("AccountId"), item: members(arn()), want: plan.Binding{From: plan.FromScanUnit, Path: "Account"}},
		{name: "TheResourceId", input: text("ResourceArn"), item: members(arn()), want: plan.Binding{From: plan.FromResourceId}},
		{name: "TheResourceIdForAPatternThatHasOne", input: withPattern("CageName", "^arn:.*|[a-z]+$"), item: members(arn()), want: plan.Binding{From: plan.FromResourceId}},
		{
			name: "TheResourceIdForABareIdentifier", input: text("Identifier"), item: members(arn()), kind: hints.AcceptsArn, target: "zoo:GetCage:Identifier", value: true,
			want: plan.Binding{From: plan.FromResourceId},
		},
		{
			name: "EachValueThatTheItemLacks", input: oneOf("Part", "size", "Colour", "smell"), item: members(arn(), text("Colour")),
			want: plan.Binding{From: plan.FromEachValue, Values: value(`"size"`)},
		},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			in := zoo(
				[]published.Schema{schema("Cage", "ListCages", "GetCage")}, operation("ListCages", nil, members(listOf("Cages", one.item...))),
				operation("GetCage", members(needs(one.input)), members(text("Size"), text("Colour"))),
			)
			if one.kind != "" {
				addHint(t, &in, one.kind, one.target, one.value)
			}
			plans, _ := run(t, in)
			if len(plans["Cage"].Reads) != 1 {
				t.Fatalf("the plan has %d reads, want 1", len(plans["Cage"].Reads))
			}
			same(t, "the inputs", plans["Cage"].Reads[0].Inputs, map[string]plan.Binding{one.input.Name: one.want})
		})
	}
}

// TestReadsThatNeedAnotherRead covers "an earlier read's answer" of the design: a read can
// take what an earlier one lists, in whatever order the handler names them.
func TestReadsThatNeedAnotherRead(t *testing.T) {
	t.Parallel()

	rule := structure(text("RuleId"), text("Text"))
	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", "GetRule GetBird ListCageRules ListBirds")},
		operation("ListCages", nil, members(listOf("Cages", arn(), text("CageId")))),
		operation("ListBirds", members(needs(text("CageId"))), members(texts("BirdNames"))),
		operation("GetBird", members(needs(text("BirdName"))), members(text("Song"))),
		operation("ListCageRules", members(needs(text("CageId"))), members(of("Rules", &smithy.Shape{Kind: smithy.List, Element: rule}))),
		operation("GetRule", members(needs(text("RuleId"))), members(of("Rule", rule))),
	)
	plans, _ := run(t, in)
	got := map[string]plan.Binding{}
	for _, read := range plans["Cage"].Reads {
		for name, binding := range read.Inputs {
			got[read.Operation+"."+name] = binding
		}
	}
	same(t, "the inputs", got, map[string]plan.Binding{
		"ListBirds.CageId": {From: plan.FromItem, Path: "CageId"}, "ListCageRules.CageId": {From: plan.FromItem, Path: "CageId"},
		"GetBird.BirdName": {From: plan.FromRead, Operation: "ListBirds", Items: "BirdNames"},
		"GetRule.RuleId":   {From: plan.FromRead, Operation: "ListCageRules", Items: "Rules", Path: "RuleId"},
	})
}

// TestReadWithNoSource covers "The generator stops with an error" of the design for a read:
// an input that no rule binds is a miss.
func TestReadWithNoSource(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", "GetCage")}, operation("ListCages", nil, members(listOf("Cages", arn()))),
		operation("GetCage", members(needs(text("Keeper"))), nil),
	)
	refused(t, in, planner.ErrMiss)
}

// TestAReadNamesTheListedItem covers rule 1 below the generation table of the design, "A
// type with several resources per parent". A read of a bar whose required input names the
// cage alone would give every bar of the cage the same answer.
func TestAReadNamesTheListedItem(t *testing.T) {
	t.Parallel()

	arnOrName := of("CageName", &smithy.Shape{Kind: smithy.String, Pattern: "^arn:.*|[a-z]+$"})
	fromCage := plan.Binding{From: plan.FromParent, Type: "AWS::Zoo::Cage", Path: "CageName"}
	cases := []struct {
		name   string
		inputs []smithy.Member
		bar    []smithy.Member
		want   map[string]plan.Binding
	}{
		{
			name: "ByAnOptionalInput", inputs: members(needs(text("CageName")), text("Number")), bar: members(arn(), text("Number")),
			want: map[string]plan.Binding{"CageName": fromCage, "Number": {From: plan.FromItem, Path: "Number"}},
		},
		{
			name: "ByAnArnInPlaceOfTheParent", inputs: members(needs(arnOrName), text("Number")), bar: members(arn(), text("CageArn")),
			want: map[string]plan.Binding{"CageName": {From: plan.FromItem, Path: "CageArn"}},
		},
		{name: "ByNothing", inputs: members(needs(text("CageName")), text("Number")), bar: members(arn())},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			in := zoo(
				[]published.Schema{schema("Cage", "ListCages", ""), schema("Bar", "ListBars", "GetBar")},
				operation("ListCages", nil, members(listOf("Cages", arn(), text("CageName")))),
				operation("ListBars", members(needs(text("CageName"))), members(listOf("Bars", one.bar...))),
				operation("GetBar", one.inputs, members(text("Size"))),
			)
			if one.want == nil {
				refused(t, in, planner.ErrMiss)
				return
			}
			plans, _ := run(t, in)
			got := plans["Bar"].Reads[0].Inputs
			for name, binding := range got {
				binding.Pattern = ""
				got[name] = binding
			}
			same(t, "the inputs", got, one.want)
		})
	}
}

// TestTwoModelsOfOneService covers the design's rule for API models that share an IAM
// prefix and an operation name: each parent is asked through the model that lists it.
func TestTwoModelsOfOneService(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", "GetSize"), schema("Pond", "ListPonds", "GetSize"), schema("Sign", "", "GetSign GetSize")},
		operation("ListCages", nil, members(listOf("Cages", arn()))), operation("GetSign", members(needs(text("ResourceArn"))), members(text("Text"), text("RevisionId"))),
		operation("GetSize", members(needs(text("ResourceArn"))), members(text("Size"))),
	)
	water := []*smithy.Operation{
		operation("ListPonds", nil, members(listOf("Ponds", arn()))), operation("GetSign", members(needs(text("resourceArn"))), members(text("text"), text("revisionId"))),
		operation("GetSize", members(needs(text("ResourceArn"))), members(text("Size"))),
	}
	for _, one := range water {
		one.Service = "zoowater"
	}
	in.Models = append(in.Models, &smithy.Model{Service: "zoowater", SigningName: "zoo", Operations: water})
	in.References[0].Actions = append(in.References[0].Actions, published.Action{Name: "zoo:ListPonds"})
	actsOn(in, "GetSign", "cage", "pond")
	addHint(t, &in, hints.Volatile, "AWS::Zoo::Sign", []string{"RevisionId"})
	plans, _ := run(t, in)
	sign := plans["Sign"]
	same(t, "the inputs", sign.List.Inputs, map[string]plan.Binding{"ResourceArn": {From: plan.FromParents, Parents: []plan.Parent{
		{Type: "AWS::Zoo::Cage"},
		{Type: "AWS::Zoo::Pond", Input: "resourceArn", Call: &plan.List{Service: "zoowater", Operation: "GetSign", Action: "zoo:GetSign"}},
	}}})
	same(t, "the volatile paths", sign.Volatile, []string{"RevisionId", "revisionId"})
	if cage, pond := plans["Cage"].Reads[0], plans["Pond"].Reads[0]; cage.Service != "zoo" || pond.Service != "zoowater" {
		t.Errorf("the cage is read through %s and the pond through %s, want zoo and zoowater", cage.Service, pond.Service)
	}
	if len(sign.Reads) != 0 {
		t.Errorf("the sign has the reads %+v, want none: another plan makes that call", sign.Reads)
	}
	same(t, "the parents", sign.ResourceId, plan.ResourceId{Rule: plan.Derived, Parents: []string{"AWS::Zoo::Cage", "AWS::Zoo::Pond"}})

	// The model that has the name of the prefix comes first, in whatever order they are read,
	// and whichever name comes first in the alphabet.
	slices.Reverse(in.Models)
	again, _ := run(t, in)
	same(t, "the plans from the models in the other order", again, plans)
	for _, one := range water {
		one.Service = "aquarium"
	}
	in.Models[0].Service = "aquarium"
	again, _ = run(t, in)
	if cage := again["Cage"].Reads[0]; cage.Service != "zoo" {
		t.Errorf("the cage is read through %s, want zoo", cage.Service)
	}
}

// TestMoreParents covers the kind more_parents in the design.
func TestMoreParents(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", ""), schema("Pond", "ListPonds", ""), schema("Sign", "", "GetSign")},
		operation("ListCages", nil, members(listOf("Cages", arn()))), operation("ListPonds", nil, members(listOf("Ponds", arn()))),
		operation("GetSign", members(needs(text("ResourceArn"))), members(text("Text"))),
	)
	actsOn(in, "GetSign", "cage")
	addHint(t, &in, hints.MoreParents, "AWS::Zoo::Sign:ResourceArn", []string{"AWS::Zoo::Pond"})
	plans, _ := run(t, in)
	same(t, "the parents", plans["Sign"].ResourceId.Parents, []string{"AWS::Zoo::Cage", "AWS::Zoo::Pond"})

	in.Hints = nil
	addHint(t, &in, hints.MoreParents, "AWS::Zoo::Sign:ResourceArn", []string{"AWS::Zoo::Lake"})
	refused(t, in, planner.ErrHint)
}

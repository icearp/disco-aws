package planner_test

import (
	"testing"

	"github.com/icearp/disco-aws/gen/hints"
	"github.com/icearp/disco-aws/gen/planner"
	"github.com/icearp/disco-aws/gen/published"
	"github.com/icearp/disco-aws/gen/smithy"
	"github.com/icearp/disco-aws/internal/plan"
)

// TestResourceId covers "ResourceId" in the generation table of the design, for a type
// under no other: its own ARN member, else an ARN format that is named exactly like it.
func TestResourceId(t *testing.T) {
	t.Parallel()

	const cageFormat = "arn:${Partition}:zoo:${Region}:${Account}:cage/${CageId}"
	cases := []struct {
		name    string
		item    []smithy.Member
		formats map[string]string
		kind    hints.Kind
		value   any
		want    plan.ResourceId
		wantErr error
	}{
		{name: "TheMemberArn", item: members(text("OutpostArn"), text("Arn")), want: plan.ResourceId{Rule: plan.Member, Path: "Arn"}},
		{name: "TheMemberNamedAfterTheType", item: members(text("OutpostArn"), text("CageArn")), want: plan.ResourceId{Rule: plan.Member, Path: "CageArn"}},
		{name: "TheMemberThatEndsLikeTheType", item: members(text("OutpostArn"), text("ZooCageArn")), want: plan.ResourceId{Rule: plan.Member, Path: "ZooCageArn"}},
		{
			name: "NotTheArnOfAnotherThing", item: members(text("OutpostArn"), text("CageId")), formats: map[string]string{"cage": "cage/${CageId}"},
			want: plan.ResourceId{Rule: plan.Format, Format: cageFormat, Parts: map[string]string{"CageId": "CageId"}},
		},
		{
			name: "AHintedNameOfTheFormat", item: members(text("CageId")), formats: map[string]string{"box": "cage/${CageId}"}, kind: hints.IamResource, value: "box",
			want: plan.ResourceId{Rule: plan.Format, Format: cageFormat, Parts: map[string]string{"CageId": "CageId"}},
		},
		{name: "AHintedMember", item: members(text("Number")), kind: hints.ResourceIdField, value: "Number", want: plan.ResourceId{Rule: plan.Member, Path: "Number"}},
		{name: "AHintedMemberThatIsNotThere", item: members(text("Number")), kind: hints.ResourceIdField, value: "Other", wantErr: planner.ErrHint},
		{name: "AFormatWithAPartThatNothingHas", item: members(text("Number")), formats: map[string]string{"cage": "cage/${CageId}"}, wantErr: planner.ErrMiss},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			in := zoo([]published.Schema{schema("Cage", "ListCages", "")}, operation("ListCages", nil, members(listOf("Cages", one.item...))))
			for resource, rest := range one.formats {
				format(in, resource, rest)
			}
			if one.kind != "" {
				addHint(t, &in, one.kind, "AWS::Zoo::Cage", one.value)
			}
			if one.wantErr != nil {
				refused(t, in, one.wantErr)
				return
			}
			plans, report := run(t, in)
			same(t, "the rule", plans["Cage"].ResourceId, one.want)
			same(t, "the rule in the report", report.ResourceIds["AWS::Zoo::Cage"], one.want)
		})
	}
}

// TestTwoFormatsFit covers the same row: a type that two ARN formats fit is a miss,
// whether they are of two resources or of one.
func TestTwoFormatsFit(t *testing.T) {
	t.Parallel()

	in := zoo([]published.Schema{schema("Cage", "ListBoxes", "")}, operation("ListBoxes", nil, members(listOf("Boxes", text("Number")))))
	format(in, "cage", "cage/${Number}")
	format(in, "boxe", "box/${Number}")
	refused(t, in, planner.ErrMiss)

	delete(in.References[0].Formats, "boxe")
	in.References[0].Formats["cage"] = append(in.References[0].Formats["cage"], "arn:${Partition}:zoo:::cage/${Number}")
	refused(t, in, planner.ErrMiss)
}

// TestChildId covers rule 2 of "ResourceId" in the design: a type that nothing gives an ARN
// has an ID under its parent, with the key of its CloudFormation schema.
func TestChildId(t *testing.T) {
	t.Parallel()

	const cage, bar = "AWS::Zoo::Cage", "AWS::Zoo::Bar"
	under := []string{cage}
	byCage := members(needs(text("CageId")))
	cases := []struct {
		name string

		// list are the inputs of the call that lists the bars, and answer is what it returns.
		// It is not a list for a type with one resource under each parent.
		list, answer []smithy.Member

		key []string

		// remove are the inputs of the call that deletes a bar.
		remove []smithy.Member

		hints   map[hints.Kind]any
		want    plan.ResourceId
		wantErr error
	}{
		{
			name: "TheKeyThatDoesNotNameTheParent", list: byCage, answer: members(listOf("Bars", text("CageId"), text("Number"))), key: []string{"CageId", "Number"},
			want: plan.ResourceId{Rule: plan.Derived, Parents: under, Key: []string{"Number"}},
		},
		{
			name: "AKeyOneLevelDown", list: byCage, answer: members(listOf("Bars", of("Place", structure(text("Number"))))), key: []string{"Number"},
			want: plan.ResourceId{Rule: plan.Derived, Parents: under, Key: []string{"Place.Number"}},
		},
		{
			name: "AKeyThatTheItemLacks", list: byCage, answer: members(listOf("Bars", text("Number"))), key: []string{"Id"}, wantErr: planner.ErrMiss,
		},
		{
			name: "AHintedKey", list: byCage, answer: members(listOf("Bars", text("Number"))), key: []string{"Id"},
			hints: map[hints.Kind]any{hints.ChildKey: []string{"Number"}}, want: plan.ResourceId{Rule: plan.Derived, Parents: under, Key: []string{"Number"}},
		},
		{
			name: "OneUnderEachParent", list: byCage, answer: members(text("Size")), key: []string{"CageId"}, want: plan.ResourceId{Rule: plan.Derived, Parents: under},
		},
		{
			name: "AnInputOfTheDeleteCallJoinsTheKey", list: byCage, answer: members(listOf("Bars", text("Number"), text("Side"))), key: []string{"Number"},
			remove: members(needs(text("CageId")), needs(text("Number")), text("Side"), text("DryRun")),
			want:   plan.ResourceId{Rule: plan.Derived, Parents: under, Key: []string{"Number", "Side"}, MayBeAbsent: []string{"Side"}},
		},
		{
			name: "AnInputOfTheDeleteCallThatTheItemLacks", list: byCage, answer: members(listOf("Bars", text("Number"))), key: []string{"Number"},
			remove: members(needs(text("CageId")), needs(text("Number")), text("Side")), wantErr: planner.ErrMiss,
		},
		{
			name: "AMemberNamesTheParent", answer: members(listOf("Bars", text("CageId"), text("Number"))), key: []string{"CageId", "Number"},
			hints: map[hints.Kind]any{hints.BelongsTo: cage}, want: plan.ResourceId{Rule: plan.Derived, Parents: under, ParentMember: "CageId", Key: []string{"Number"}},
		},
		{
			name: "AHintedMemberNamesTheParent", answer: members(listOf("Bars", text("Keeper"), text("Number"))), key: []string{"Number"},
			hints: map[hints.Kind]any{hints.BelongsTo: cage, hints.ParentField: "Keeper"}, want: plan.ResourceId{Rule: plan.Derived, Parents: under, ParentMember: "Keeper", Key: []string{"Number"}},
		},
		{
			name: "NothingNamesTheParent", answer: members(listOf("Bars", text("Number"))), key: []string{"Number"},
			hints: map[hints.Kind]any{hints.BelongsTo: cage}, wantErr: planner.ErrMiss,
		},
		{name: "UnderTheAccount", answer: members(listOf("Bars", text("Number"))), key: []string{"Number"}, want: plan.ResourceId{Rule: plan.Derived, Key: []string{"Number"}}},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			child := schema("Bar", "ListBars", "")
			child.Key = one.key
			operations := []*smithy.Operation{
				operation("ListCages", nil, members(listOf("Cages", arn(), text("CageId"), text("Keeper")))), operation("ListBars", one.list, one.answer),
			}
			if one.remove != nil {
				child.Handlers["delete"] = []string{"zoo:DeleteBar"}
				operations = append(operations, operation("DeleteBar", one.remove, nil))
			}
			in := zoo([]published.Schema{schema("Cage", "ListCages", ""), child}, operations...)
			for kind, value := range one.hints {
				addHint(t, &in, kind, bar, value)
			}
			if one.wantErr != nil {
				refused(t, in, one.wantErr)
				return
			}
			plans, report := run(t, in)
			same(t, "the rule", plans["Bar"].ResourceId, one.want)
			if check := report.KeyChecks[bar]; one.remove != nil && check != "DeleteBar" {
				t.Errorf("the report says that the key was compared with %q, want DeleteBar", check)
			}
		})
	}
}

// TestAPartWithCallsOfItsOwn covers "Contained parts" of the design: a part that a call of
// its own returns is a resource under the other type. Of several such calls that list, the
// one named after the type lists it.
func TestAPartWithCallsOfItsOwn(t *testing.T) {
	t.Parallel()

	door := schema("CageDoor", "", "ListCageDoor ListHinges GetHandle")
	door.Key = []string{"Number"}
	byCage := members(needs(text("CageId")))
	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", ""), door}, operation("ListCages", nil, members(listOf("Cages", arn(), text("CageId")))),
		operation("ListCageDoor", byCage, members(listOf("Doors", text("Number")))), operation("ListHinges", members(needs(text("CageId")), text("Number")), members(listOf("Hinges", text("Side")))),
		operation("GetHandle", members(needs(text("Number"))), members(text("Colour"))),
	)
	plans, _ := run(t, in)
	if list := plans["CageDoor"].List.Operation; list != "ListCageDoor" {
		t.Errorf("the part is listed by %q, want ListCageDoor", list)
	}
	same(t, "the rule", plans["CageDoor"].ResourceId, plan.ResourceId{Rule: plan.Derived, Parents: []string{"AWS::Zoo::Cage"}, Key: []string{"Number"}})
}

// TestAListThatIsAProperty covers the design's rule for a type with a list for a property:
// the answer is one resource, and the list is its content.
func TestAListThatIsAProperty(t *testing.T) {
	t.Parallel()

	menu := schema("Menu", "GetMenu", "")
	menu.Properties = []string{"Dishes"}
	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", ""), menu}, operation("ListCages", nil, members(listOf("Cages", arn(), text("CageId")))),
		operation("GetMenu", members(needs(text("CageId"))), members(listOf("Dishes", text("Name")))),
	)
	plans, _ := run(t, in)
	if items := plans["Menu"].List.Items; len(items) != 0 {
		t.Errorf("the plan has its items at %q, want the whole answer as one", items)
	}
	same(t, "the rule", plans["Menu"].ResourceId, plan.ResourceId{Rule: plan.Derived, Parents: []string{"AWS::Zoo::Cage"}})
}

// TestADerivedIdLeavesNoUniqueId covers "Unique ID and creation time" under "Resource identity"
// in the design: a resource whose ResourceId disco makes has no ID of its own at AWS, whatever
// the member that is named after its type.
func TestADerivedIdLeavesNoUniqueId(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", ""), schema("CageDoor", "ListCageDoors", "")},
		operation("ListCages", nil, members(listOf("Cages", arn(), text("CageId")))),
		operation("ListCageDoors", members(needs(text("CageId"))), members(listOf("CageDoors", text("CageDoorId")))),
	)
	addHint(t, &in, hints.ChildKey, "AWS::Zoo::CageDoor", []string{"CageDoorId"})
	plans, _ := run(t, in)
	if got := plans["CageDoor"]; got.ResourceId.Rule != plan.Derived || got.UniqueId != "" {
		t.Errorf("the plan has the ResourceId %+v and the unique ID %q, want a derived one and none", got.ResourceId, got.UniqueId)
	}
}

// TestTypesThatAreOneResource covers "types that name the same resource" in the design: they
// share one plan, which is named after what the list call lists, and a plan that refers to
// one of them has the new name.
func TestTypesThatAreOneResource(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("BigCage", "ListCages", "GetSize"), schema("SmallCage", "ListCages", "GetSize GetColour"), schema("Bar", "ListBars", "")},
		operation("ListCages", nil, members(listOf("Cages", arn(), text("CageId")))),
		operation("GetSize", members(needs(text("CageId"))), members(text("Size"))), operation("GetColour", members(needs(text("CageId"))), members(text("Colour"))),
		operation("ListBars", members(needs(text("ResourceArn"))), members(text("Count"))),
	)
	actsOn(in, "ListBars", "cage")
	plans, _ := run(t, in)
	merged := plans["Cage"]
	same(t, "the types it stands for", merged.Merges, []string{"AWS::Zoo::BigCage", "AWS::Zoo::SmallCage"})
	var reads []string
	for _, read := range merged.Reads {
		reads = append(reads, read.Operation)
	}
	same(t, "the reads", reads, []string{"GetSize", "GetColour"})
	if len(plans) != 2 {
		t.Errorf("there are %d plans, want the merged one and the bar's", len(plans))
	}
	for _, name := range plans["Bar"].ResourceId.Parents {
		if name != "AWS::Zoo::Cage" {
			t.Errorf("the bar has the parent %s, want the merged type", name)
		}
	}
}

// TestTypesListedWithOtherInputs covers the same rule where it must not apply: two types that
// one operation lists with other inputs are not one resource.
func TestTypesListedWithOtherInputs(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("BigCage", "ListCages", ""), schema("SmallCage", "ListCages", "")},
		operation("ListCages", members(text("Kind")), members(listOf("Cages", arn()))),
	)
	addHint(t, &in, hints.ListInputValue, "AWS::Zoo::BigCage", []map[string]any{{"Kind": "big"}})
	plans, _ := run(t, in)
	if len(plans) != 2 || len(plans["BigCage"].List.Inputs) != 1 || len(plans["SmallCage"].List.Inputs) != 0 {
		t.Errorf("the plans are %+v, want one for each type, and an input for the big cage alone", plans)
	}
}

// TestTypesInOneAnswer covers the same for two types that one operation lists in two lists.
func TestTypesInOneAnswer(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Lion", "ListAnimals", ""), schema("Tiger", "ListAnimals", "")},
		operation("ListAnimals", nil, members(listOf("Lions", arn()), listOf("Tigers", arn()))),
	)
	addHint(t, &in, hints.ItemsPath, "AWS::Zoo::Lion", []string{"Lions"})
	addHint(t, &in, hints.ItemsPath, "AWS::Zoo::Tiger", []string{"Tigers"})
	plans, _ := run(t, in)
	same(t, "the lions", plans["Lion"].List.Items, []string{"Lions"})
	same(t, "the tigers", plans["Tiger"].List.Items, []string{"Tigers"})
}

// TestAPartOfAPart covers "The generator stops with an error" of the design: a part whose
// parent is a part that nothing has listed cannot be placed, and that is a miss.
func TestAPartOfAPart(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Zone", "ListZones", ""), schema("CageDoor", "", "ListZones ListCageDoors"), schema("Lock", "", "ListLocks")},
		operation("ListZones", nil, members(listOf("Zones", arn()))), operation("ListCageDoors", nil, members(listOf("Doors", text("DoorId")))),
		operation("ListLocks", nil, members(listOf("Locks", text("LockId")))),
	)
	addHint(t, &in, hints.BelongsTo, "AWS::Zoo::CageDoor", "AWS::Zoo::Lock")
	addHint(t, &in, hints.BelongsTo, "AWS::Zoo::Lock", "AWS::Zoo::Zone")
	refused(t, in, planner.ErrMiss)
}

// TestAGapMakesNoCall covers "Contained parts" of the design: the calls of a type that is not
// planned are never made, so they do not cover a part.
func TestAGapMakesNoCall(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Bar", "ListBars", ""), schema("BarStool", "", "ListBars")},
		operation("ListBars", members(needs(text("Farm"))), members(listOf("Bars", arn()))),
	)
	actsOn(in, "ListBars", "farm")
	in.References[0].Formats["farm"] = []string{"arn:${Partition}:country:${Region}:${Account}:farm/${Farm}"}
	refused(t, in, planner.ErrMiss)
}

// TestAPartOfAGap covers "Contained parts" of the design: what is recorded with another type is
// recorded only if that type is.
func TestAPartOfAGap(t *testing.T) {
	t.Parallel()

	for _, kind := range []hints.Kind{hints.BelongsTo, hints.SameResourceAs} {
		in := zoo(
			[]published.Schema{schema("Bar", "ListBars", ""), schema("Stool", "", "ListStools"), schema("Zone", "ListZones", "ListStools")},
			operation("ListBars", members(needs(text("Farm"))), members(listOf("Bars", arn()))),
			operation("ListZones", nil, members(listOf("Zones", arn()))), operation("ListStools", nil, members(listOf("Stools", text("Size")))),
		)
		actsOn(in, "ListBars", "farm")
		in.References[0].Formats["farm"] = []string{"arn:${Partition}:country:${Region}:${Account}:farm/${Farm}"}
		addHint(t, &in, kind, "AWS::Zoo::Stool", "AWS::Zoo::Bar")
		refused(t, in, planner.ErrMiss)
	}
}

// TestPartsOfEachOther covers the same for two types that hints make parts of each other.
func TestPartsOfEachOther(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Lock", "ListLocks", ""), schema("Key", "ListKeys", "")},
		operation("ListLocks", nil, members(listOf("Locks", arn()))), operation("ListKeys", nil, members(listOf("Keys", arn()))),
	)
	addHint(t, &in, hints.SameResourceAs, "AWS::Zoo::Lock", "AWS::Zoo::Key")
	addHint(t, &in, hints.SameResourceAs, "AWS::Zoo::Key", "AWS::Zoo::Lock")
	refused(t, in, planner.ErrMiss)
}

// TestTypesThatDifferInAFact covers "Types that are one resource" of the design: nothing says
// which of two facts is right, so the generator stops.
func TestTypesThatDifferInAFact(t *testing.T) {
	t.Parallel()

	for _, one := range []struct {
		kind  hints.Kind
		value any
	}{
		{kind: hints.CallRegion, value: "us-west-2"},
		{kind: hints.Volatile, value: []string{"Size"}},
		{kind: hints.OnlyItemsWith, value: "Size"},
	} {
		in := zoo([]published.Schema{schema("CageIn", "ListCageRules", ""), schema("CageOut", "ListCageRules", "")}, operation("ListCageRules", nil, members(listOf("Rules", arn(), text("Size")))))
		plans, _ := run(t, in)
		same(t, "the merged types", plans["CageRule"].Merges, []string{"AWS::Zoo::CageIn", "AWS::Zoo::CageOut"})
		addHint(t, &in, one.kind, "AWS::Zoo::CageOut", one.value)
		refused(t, in, planner.ErrMiss)
	}
}

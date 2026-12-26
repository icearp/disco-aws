package planner_test

import (
	"testing"

	"github.com/icearp/disco-aws/gen/hints"
	"github.com/icearp/disco-aws/gen/planner"
	"github.com/icearp/disco-aws/gen/published"
	"github.com/icearp/disco-aws/gen/smithy"
	"github.com/icearp/disco-aws/internal/plan"
)

// arn is a member of an item that is its own ARN by the general rule.
func arn() smithy.Member { return text("Arn") }

// TestListCall covers "Which call lists the type" in the generation table of the design:
// the calls that the list handler names are narrowed until one is left.
func TestListCall(t *testing.T) {
	t.Parallel()

	cages := operation("ListCages", nil, members(listOf("Cages", arn())))
	cases := []struct {
		name    string
		schema  published.Schema
		others  []*smithy.Operation
		want    string
		wantErr error
	}{
		{name: "TheOnlyOne", schema: schema("Cage", "ListCages", ""), want: "ListCages"},
		{
			name: "NotACallForTags", schema: schema("Cage", "ListCageTags ListCages", ""), want: "ListCages",
			others: []*smithy.Operation{operation("ListCageTags", nil, members(tags("Tags")))},
		},
		{
			name: "NotOneWithoutAList", schema: schema("Cage", "GetZoo ListCages", ""), want: "ListCages",
			others: []*smithy.Operation{operation("GetZoo", nil, members(text("Name")))},
		},
		{
			name: "NotOneThatNeedsAnInput", schema: schema("Cage", "ListCagesOf ListCages", ""), want: "ListCages",
			others: []*smithy.Operation{operation("ListCagesOf", members(needs(text("Keeper"))), members(listOf("Cages", arn())))},
		},
		{
			name: "TheOneNamedAfterTheType", schema: schema("Cage", "ListKeepers ListCages", ""), want: "ListCages",
			others: []*smithy.Operation{operation("ListKeepers", nil, members(listOf("Keepers", arn())))},
		},
		{
			name: "SeveralAreLeft", schema: schema("Cage", "ListKeepers ListVisitors", ""), wantErr: planner.ErrMiss,
			others: []*smithy.Operation{
				operation("ListKeepers", nil, members(listOf("Keepers", arn()))), operation("ListVisitors", nil, members(listOf("Visitors", arn()))),
			},
		},
		{name: "NoneIsLeft", schema: schema("Cage", "CreateCage", ""), wantErr: planner.ErrMiss},
		{name: "TheReadHandlerOfATypeWithNoListHandler", schema: schema("Cage", "", "ListCages"), want: "ListCages"},
		{name: "TheReadNamedAfterAWildcard", schema: schema("Cage", "zoo:List*", ""), want: "ListCages"},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			in := zoo([]published.Schema{one.schema}, append(one.others, cages, operation("CreateCage", nil, nil))...)
			if one.wantErr != nil {
				refused(t, in, one.wantErr)
				return
			}
			plans, _ := run(t, in)
			if got := plans["Cage"].List.Operation; got != one.want {
				t.Errorf("the type is listed by %q, want %q", got, one.want)
			}
		})
	}
}

// TestCallsLeftOut covers "the calls left out, each with its reason" of the report in the
// design: an action of a handler that gives no call is noted.
func TestCallsLeftOut(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", "zoo:CreateCage zoo:GetFilm aws:GetBill zoo:Eat* zoo:ListNothing zoo:GetSecret zoo:GetZoo")},
		operation("ListCages", nil, members(listOf("Cages", arn()))), operation("CreateCage", nil, nil),
		operation("GetFilm", members(needs(arn())), nil), operation("GetSecret", members(needs(arn())), nil), operation("GetZoo", nil, nil),
	)
	for i, action := range in.References[0].Actions {
		in.References[0].Actions[i].DataPlane = action.Name == "zoo:GetFilm"
	}
	in.Denied = []hints.Denied{{Operation: "zoo:getsecret"}, {Operation: "zoo:GetOther"}}
	plans, report := run(t, in)
	if reads := plans["Cage"].Reads; len(reads) != 0 {
		t.Errorf("the plan makes the reads %+v, want none", reads)
	}
	same(t, "the calls set aside", report.SetAside["AWS::Zoo::Cage"], []string{
		"aws:GetBill: an action of another service", "zoo:CreateCage: not a read",
		"zoo:Eat*: a wildcard that no read operation named after the type matches", "zoo:GetFilm: reads the data in a resource",
		"zoo:GetZoo: takes no identifier", "zoo:ListNothing: no read operation found for it",
	})
	same(t, "the denied calls", report.Denied, map[string][]string{"AWS::Zoo::Cage": {"zoo:getsecret"}})
	same(t, "the idle deny entries", report.DeniedIdle, []string{"zoo:getother"})
}

// TestADeniedCallIsNeverMade covers "The two deny-lists" of the design: a deny-list keeps a
// call out that a wildcard stands for, and stops the generator where a plan cannot do
// without the call.
func TestADeniedCallIsNeverMade(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", "zoo:GetCage*")}, operation("ListCages", nil, members(listOf("Cages", arn()))),
		operation("GetCage", members(needs(arn())), members(text("Code"))), operation("GetCages", members(needs(arn())), members(text("Size"))),
	)
	in.Denied = []hints.Denied{{Operation: "zoo:GetCage"}}
	plans, report := run(t, in)
	if reads := plans["Cage"].Reads; len(reads) != 1 || reads[0].Operation != "GetCages" {
		t.Errorf("the plan makes the reads %+v, want GetCages alone", reads)
	}
	same(t, "the denied calls", report.Denied, map[string][]string{"AWS::Zoo::Cage": {"zoo:getcage"}})

	in = zoo(
		[]published.Schema{schema("Bar", "ListBars", "")}, operation("ListBars", members(needs(text("Kind"))), members(listOf("Bars", arn()))),
		operation("ListKinds", nil, members(listOf("Kinds", text("Name")))),
	)
	addHint(t, &in, hints.ListInputFromCall, "AWS::Zoo::Bar", map[string]hints.Source{"Kind": {Operation: "ListKinds", Path: "Name"}})
	run(t, in)
	in.Denied = []hints.Denied{{Operation: "zoo:ListKinds"}}
	refused(t, in, planner.ErrMiss)
}

// TestADeniedOperationWithAnotherAction covers the same for an operation that an IAM action of
// another name allows: an entry of a deny-list names the operation, or its action.
func TestADeniedOperationWithAnotherAction(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"zoo:GetCageLock", "zoo:GetLockCode"} {
		in := zoo(
			[]published.Schema{schema("Cage", "ListCages", "GetLockCode")}, operation("ListCages", nil, members(listOf("Cages", arn()))),
			operation("GetCageLock", members(needs(arn())), members(text("Code"))),
		)
		in.References[0].Actions[1] = published.Action{Name: "zoo:GetLockCode", Operations: []string{"GetCageLock"}}
		plans, _ := run(t, in)
		if reads := plans["Cage"].Reads; len(reads) != 1 {
			t.Fatalf("with nothing denied, the plan makes the reads %+v, want one", reads)
		}
		in.Denied = []hints.Denied{{Operation: name}}
		plans, report := run(t, in)
		if reads := plans["Cage"].Reads; len(reads) != 0 || len(report.DeniedIdle) != 0 {
			t.Errorf("with %s denied, the plan makes the reads %+v, and the idle entries are %q, want none", name, reads, report.DeniedIdle)
		}
	}
}

// TestASecondVersion covers "Which reads the type needs" in the generation table of the design,
// where an operation has a second version: AWS can refuse the first, and has no action for the second.
// An operation that needs other inputs, or has an action of its own, is none.
func TestASecondVersion(t *testing.T) {
	t.Parallel()

	for _, one := range []struct {
		name      string
		input     smithy.Member
		ownAction bool
		reads     int
	}{
		{name: "WithTheSameInputs", input: arn(), reads: 2},
		{name: "WithAnotherInput", input: text("Number"), reads: 1},
		{name: "WithAnActionOfItsOwn", input: arn(), ownAction: true, reads: 1},
	} {
		in := zoo(
			[]published.Schema{schema("Cage", "ListCages", "GetCageLock")}, operation("ListCages", nil, members(listOf("Cages", arn(), text("Number")))),
			operation("GetCageLock", members(needs(arn())), members(text("Code"))), operation("GetCageLockV2", members(needs(one.input)), members(text("Code"))),
		)
		actions := []published.Action{{Name: "zoo:ListCages"}, {Name: "zoo:GetCageLock", Operations: []string{"GetCageLock", "GetCageLockV2"}}}
		if one.ownAction {
			actions = append(actions, published.Action{Name: "zoo:GetCageLockV2", Operations: []string{"GetCageLockV2"}})
		}
		in.References[0].Actions = actions
		plans, _ := run(t, in)
		reads := plans["Cage"].Reads
		if len(reads) != one.reads || reads[len(reads)-1].Action != "zoo:GetCageLock" {
			t.Errorf("%s: the plan makes the reads %+v, want %d that zoo:GetCageLock allows", one.name, reads, one.reads)
		}
	}
}

// TestAWildcardAndActions covers the same for a handler that names its actions with a wildcard:
// the action of each operation is the one that the Service Reference has for it.
func TestAWildcardAndActions(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", "zoo:Get*")}, operation("ListCages", nil, members(listOf("Cages", arn()))),
		operation("GetCage", members(needs(arn())), members(text("Code"))),
	)
	in.References[0].Actions[1] = published.Action{Name: "zoo:GetLockCode", Operations: []string{"GetCage"}}
	plans, report := run(t, in)
	if reads := plans["Cage"].Reads; len(reads) != 1 || reads[0].Action != "zoo:GetLockCode" {
		t.Errorf("the plan makes the reads %+v, want one that zoo:GetLockCode allows", reads)
	}
	same(t, "the actions of the report", report.Actions, []string{"zoo:GetLockCode", "zoo:ListCages"})

	in.Denied = []hints.Denied{{Operation: "zoo:GetLockCode"}}
	plans, report = run(t, in)
	if reads := plans["Cage"].Reads; len(reads) != 0 || len(report.DeniedIdle) != 0 {
		t.Errorf("with the action denied, the plan makes the reads %+v, and the idle entries are %q, want none", reads, report.DeniedIdle)
	}

	in.Denied = nil
	in.References[0].Actions = append(in.References[0].Actions, published.Action{Name: "zoo:GetAnything", Operations: []string{"GetCage"}})
	refused(t, in, planner.ErrMiss)
	in.References[0].Actions = in.References[0].Actions[:1]
	refused(t, in, planner.ErrMiss)
}

// TestUnlikeLists covers "The generator stops with an error" of the design: where a list call
// answers with two lists of unlike items and nothing says which one is meant, the answer is
// not taken for one item.
func TestUnlikeLists(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"ListCages", "GetCages"} {
		in := zoo([]published.Schema{schema("Cage", name, "")}, operation(name, nil, members(arn(), listOf("Cages", arn()), listOf("Notes", text("Line")))))
		refused(t, in, planner.ErrMiss)
		// The paging data names one of the lists, and says nothing of the other.
		in.Models[0].Operations[0].Items = []string{"Cages"}
		refused(t, in, planner.ErrMiss)
		addHint(t, &in, hints.ItemsPath, "AWS::Zoo::Cage", []string{"Cages"})
		run(t, in)
	}
}

// TestTypesWithoutAHandler covers "It lists each known gap" of the report in the design: a
// type that CloudFormation can neither list nor read is a gap, and not left out in silence.
func TestTypesWithoutAHandler(t *testing.T) {
	t.Parallel()

	in := zoo([]published.Schema{schema("Cage", "ListCages", ""), schema("Key", "", "")}, operation("ListCages", nil, members(listOf("Cages", arn()))))
	plans, report := run(t, in)
	if len(plans) != 1 || report.Gaps["AWS::Zoo::Key"] == "" || len(report.Gaps) != 1 {
		t.Errorf("there are %d plans and the gaps %v, want the cage's plan and the key as a gap", len(plans), report.Gaps)
	}
}

// TestActionOfAnotherName covers "IAM actions" in the generation table of the design: where
// no operation has the name of an action, the Service Reference says which one it allows. A
// deprecated one is not used, and the action has the spelling of the Service Reference.
func TestActionOfAnotherName(t *testing.T) {
	t.Parallel()

	old := operation("ListOldCages", nil, members(listOf("Cages", arn())))
	old.Deprecated = true
	in := zoo([]published.Schema{schema("Cage", "ZOO:ListAllMyCages", "")}, old, operation("ListCages", nil, members(listOf("Cages", arn()))))
	in.References[0].Actions = []published.Action{{Name: "zoo:ListAllMyCages", Operations: []string{"ListOldCages", "ListCages"}}}
	plans, report := run(t, in)
	if list := plans["Cage"].List; list.Operation != "ListCages" || list.Action != "zoo:ListAllMyCages" {
		t.Errorf("the type is listed by %s with the action %s, want ListCages with zoo:ListAllMyCages", list.Operation, list.Action)
	}
	same(t, "the actions of the report", report.Actions, []string{"zoo:ListAllMyCages"})
}

// TestItems covers "Where the items are" in the generation table of the design.
func TestItems(t *testing.T) {
	t.Parallel()

	paged := operation("ListCages", nil, members(of("Answer", structure(listOf("Notes", text("Line")), listOf("Cages", arn())))))
	paged.Items = []string{"Answer", "Cages"}
	element := structure(arn(), text("Kind"))
	twins := operation("ListCages", nil, members(
		of("Indoor", &smithy.Shape{Kind: smithy.List, Element: element}), of("Outdoor", &smithy.Shape{Kind: smithy.List, Element: element}),
	))
	nested := operation("ListCages", nil, members(listOf("Houses", listOf("Cages", arn()))))
	cases := []struct {
		name  string
		list  *smithy.Operation
		kind  hints.Kind
		value any
		want  plan.List
	}{
		{name: "OfAPage", list: paged, want: plan.List{Items: []string{"Answer", "Cages"}}},
		{name: "TheOnlyList", list: operation("ListCages", nil, members(text("Next"), listOf("Cages", arn()))), want: plan.List{Items: []string{"Cages"}}},
		{name: "TwoListsOfOneShape", list: twins, want: plan.List{Items: []string{"Indoor"}, MoreItems: []string{"Outdoor"}}},
		{name: "AHintedPath", list: nested, kind: hints.ItemsPath, value: []string{"Houses", "Cages"}, want: plan.List{Items: []string{"Houses", "Cages"}}},
		{name: "NoneWhenAnErrorSaysSo", list: twins, kind: hints.EmptyWhen, value: "NoSuchZoo", want: plan.List{Items: []string{"Indoor"}, MoreItems: []string{"Outdoor"}, EmptyWhen: "NoSuchZoo"}},
		{name: "OnlyThoseWithAMember", list: twins, kind: hints.OnlyItemsWith, value: "Kind", want: plan.List{Items: []string{"Indoor"}, MoreItems: []string{"Outdoor"}, OnlyWith: "Kind"}},
		{
			name: "NotTheParentItself", list: twins, kind: hints.ItemIsParent, value: map[string]string{"Kind": "zoo"},
			want: plan.List{Items: []string{"Indoor"}, MoreItems: []string{"Outdoor"}, ParentWhere: map[string]string{"Kind": "zoo"}},
		},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			in := zoo([]published.Schema{schema("Cage", "ListCages", "")}, one.list)
			if one.kind != "" {
				addHint(t, &in, one.kind, "AWS::Zoo::Cage", one.value)
			}
			plans, _ := run(t, in)
			got := plans["Cage"].List
			one.want.Call = got.Call
			same(t, "the list call", got, one.want)
		})
	}
}

// TestParts covers "Contained parts" of the design: a type is a part of the one that its
// list call is named after, or that reads all it reads, or whose name it starts with. A part
// whose data a planned call returns is not recorded.
func TestParts(t *testing.T) {
	t.Parallel()

	list := operation("ListCages", nil, members(listOf("Cages", arn())))
	get := operation("GetCage", members(needs(arn())), members(text("Size")))
	cases := []struct {
		name string
		part published.Schema
		hint any
	}{
		{name: "ItsListCallIsNamedAfterTheOther", part: schema("Bar", "ListCages", "")},
		{name: "TheOtherReadsAllItReads", part: schema("Bar", "", "GetCage")},
		{name: "ItsNameStartsWithTheOther", part: schema("CageDoor", "", "GetCage zoo:CreateDoor")},
		{name: "AHintSaysSo", part: schema("Bar", "", "GetCage zoo:CreateDoor"), hint: "AWS::Zoo::Cage"},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			in := zoo([]published.Schema{schema("Cage", "ListCages", "GetCage"), one.part}, list, get, operation("CreateDoor", nil, nil))
			if one.hint != nil {
				addHint(t, &in, hints.BelongsTo, one.part.Type, one.hint)
			}
			plans, report := run(t, in)
			if got := report.Parts[one.part.Type].Of; got != "AWS::Zoo::Cage" || len(plans) != 1 {
				t.Errorf("there are %d plans and the type is a part of %q, want the plan of AWS::Zoo::Cage, whose part it is", len(plans), got)
			}
		})
	}
}

// TestSameResource covers the kind same_resource_as in the design: the type is not
// recorded and its call is not made, but the action of that call stays in the policy.
func TestSameResource(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", ""), schema("Rule", "", "GetRule"), schema("Sign", "", "GetSign GetRule")},
		operation("ListCages", nil, members(listOf("Cages", arn()))),
		operation("GetSign", members(needs(text("ResourceArn"))), members(text("Text"))), operation("GetRule", members(needs(text("ResourceArn"))), members(text("Text"))),
	)
	actsOn(in, "GetSign", "cage")
	addHint(t, &in, hints.SameResourceAs, "AWS::Zoo::Rule", "AWS::Zoo::Sign")
	plans, report := run(t, in)
	if sign := plans["Sign"]; sign.List.Operation != "GetSign" || len(sign.Reads) != 0 {
		t.Errorf("the plan of the other type is %+v, want one with GetSign and no read", sign)
	}
	same(t, "the actions beside the calls", plans["Sign"].MoreActions, []string{"zoo:GetRule"})
	same(t, "the actions of the report", report.Actions, []string{"zoo:GetRule", "zoo:GetSign", "zoo:ListCages"})
	if part := report.Parts["AWS::Zoo::Rule"]; !part.SameResource || part.Of != "AWS::Zoo::Sign" {
		t.Errorf("the report has the type as %+v, want the same resource as AWS::Zoo::Sign", part)
	}
}

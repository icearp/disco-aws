package planner_test

import (
	"reflect"
	"testing"

	"github.com/icearp/disco-aws/gen/hints"
	"github.com/icearp/disco-aws/gen/planner"
	"github.com/icearp/disco-aws/gen/published"
	"github.com/icearp/disco-aws/gen/smithy"
	"github.com/icearp/disco-aws/internal/plan"
)

// at returns a member that is a time.
func at(name string) smithy.Member {
	return of(name, &smithy.Shape{Kind: smithy.Timestamp})
}

// TestFacts covers the rows of the generation table of the design for tags, names, zones,
// creation times, unique IDs, owners, volatile paths and scope. Each case changes what is
// known about a cage with an ARN, and says which facts the plan then has.
func TestFacts(t *testing.T) {
	t.Parallel()

	secret := &smithy.Shape{Kind: smithy.String, Sensitive: true}
	room := structure(text("RoomLastUsed"))
	room.Members = append(room.Members, of("Inner", room))
	cases := []struct {
		name string
		item []smithy.Member

		// get is the answer of the read GetCage, or nil for a type with no read.
		get []smithy.Member

		kind   hints.Kind
		value  any
		global bool

		want plan.Plan
	}{
		{name: "TagsOfTheItem", item: members(tags("TagSet")), want: plan.Plan{Tags: "TagSet", Name: plan.Name{Tag: "Name"}}},
		{name: "TagsOfAReadComeFirst", item: members(tags("Tags")), get: members(tags("TagList")), want: plan.Plan{Tags: "GetCage.TagList", Name: plan.Name{Tag: "Name"}}},
		{name: "TagsInAStructureOfARead", item: nil, get: members(of("Cage", structure(tags("Tags")))), want: plan.Plan{Tags: "GetCage.Cage.Tags", Name: plan.Name{Tag: "Name"}}},
		{
			name: "AMapOfTags", item: members(of("Tags", &smithy.Shape{Kind: smithy.Map, Key: &smithy.Shape{Kind: smithy.String}, Value: &smithy.Shape{Kind: smithy.String}})),
			want: plan.Plan{Tags: "Tags", Name: plan.Name{Tag: "Name"}},
		},
		{name: "NoTagsInAListOfOtherThings", item: members(tags("Variables"), listOf("TagRules", text("Key"), text("Value"), text("Rule")))},
		{name: "TheMemberName", item: members(text("CageName"), text("Name")), want: plan.Plan{Name: plan.Name{Path: "Name"}}},
		{name: "AMemberNamedAfterTheType", item: members(tags("Tags"), text("CageName")), want: plan.Plan{Tags: "Tags", Name: plan.Name{Path: "CageName"}}},
		{
			name: "ZonesOutsideLists", item: members(texts("AvailabilityZones"), of("Place", structure(text("AvailabilityZone"))), listOf("Doors", text("AvailabilityZone"))),
			want: plan.Plan{Zones: []string{"AvailabilityZones", "Place.AvailabilityZone"}},
		},
		{name: "TheTimeOfCreation", item: members(at("ChangedTime"), text("CreatedAt"), at("CreationDate")), want: plan.Plan{CreatedTime: "CreationDate"}},
		{name: "ATimeOfLaunch", item: members(at("LaunchTime"))},
		{name: "ATimeThatCanChange", item: members(at("CreationDate")), kind: hints.UnstableCreationTime, value: true},
		{name: "TheUniqueId", item: members(text("CageId"), text("KeeperId")), want: plan.Plan{UniqueId: "CageId"}},
		{name: "NoUniqueIdForTwo", item: members(text("CageId"), text("CageResourceId"))},
		{name: "AHintedUniqueId", item: members(text("Serial")), kind: hints.UniqueIdField, value: "Serial", want: plan.Plan{UniqueId: "Serial"}},
		{name: "TheOwner", item: members(text("OwnerId")), want: plan.Plan{Owner: "OwnerId"}},
		{name: "TheOwnerInTheArn", kind: hints.OwnerInArn, value: true, want: plan.Plan{OwnerInArn: true}},
		{name: "VolatilePaths", item: members(text("Weather")), kind: hints.Volatile, value: []string{"Weather"}, want: plan.Plan{Volatile: []string{"Weather"}}},
		{
			name: "VolatilePathsOfEveryAnswer", item: members(text("Weather")), get: members(text("Weather"), of("Cage", structure(text("Weather"), of("Room", structure(text("Weather")))))),
			kind: hints.Volatile, value: []string{"Weather"}, want: plan.Plan{Volatile: []string{"GetCage.Cage.Weather", "GetCage.Weather", "Weather"}},
		},
		{
			name: "WhenItWasLastUsed", item: members(of("LastUsedDate", structure(text("Region"))), text("UsedBy"), listOf("Doors", text("DoorLastUsed"))), get: members(of("Cage", structure(text("CageLastUsed")))),
			want: plan.Plan{Volatile: []string{"Doors[*].DoorLastUsed", "GetCage.Cage.CageLastUsed", "LastUsedDate"}},
		},
		{name: "WhenAThingInsideItselfWasLastUsed", item: members(of("Room", room)), want: plan.Plan{Volatile: []string{"Room.RoomLastUsed"}}},
		{
			name: "OrderedLists", item: members(texts("Steps"), texts("Colours")), get: members(texts("Steps")),
			kind: hints.Ordered, value: []string{"Steps"}, want: plan.Plan{Ordered: []string{"GetCage.Steps", "Steps"}},
		},
		{name: "AGlobalService", global: true, want: plan.Plan{Global: true}},
		{name: "ACallRegion", kind: hints.CallRegion, value: "us-west-2", want: plan.Plan{Global: true, CallRegion: "us-west-2"}},
		{
			name: "SecretPaths", item: members(of("Code", secret), of("Notes", &smithy.Shape{Kind: smithy.Map, Key: &smithy.Shape{Kind: smithy.String}, Value: secret})),
			want: plan.Plan{List: plan.List{Call: plan.Call{Secret: []string{"Cages[*].Code", "Cages[*].Notes.*"}}}},
		},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			operations := []*smithy.Operation{operation("ListCages", nil, members(listOf("Cages", append(members(arn()), one.item...)...)))}
			read := ""
			if one.get != nil {
				read = "GetCage"
				operations = append(operations, operation("GetCage", members(needs(text("CageArn"))), one.get))
			}
			in := zoo([]published.Schema{schema("Cage", "ListCages", read)}, operations...)
			if one.kind != "" {
				addHint(t, &in, one.kind, "AWS::Zoo::Cage", one.value)
			}
			if one.global {
				in.Global = []string{"zoo"}
			}
			plans, _ := run(t, in)
			got := plans["Cage"]
			got.Type, got.ResourceId, got.Reads = "", plan.ResourceId{}, nil
			got.List = plan.List{Secret: got.List.Secret}
			same(t, "the facts", got, one.want)
		})
	}
}

// TestTheUniqueIdOfAResourceWithNoArn covers "Unique ID and creation time" under "Resource
// identity" in the design: an ID that is a part of the ResourceId is a unique ID too. Another
// resource names the resource by it.
func TestTheUniqueIdOfAResourceWithNoArn(t *testing.T) {
	t.Parallel()

	list := operation("ListCages", nil, members(listOf("Cages", text("CageId"), text("KeeperId"))))
	in := zoo([]published.Schema{schema("Cage", "ListCages", "")}, list)
	in.References[0].Formats["cage"] = []string{"arn:${Partition}:zoo:${Region}:${Account}:cage/${CageId}"}
	plans, _ := run(t, in)
	if got := plans["Cage"]; got.ResourceId.Rule != plan.Format || got.UniqueId != "CageId" {
		t.Errorf("the plan has the ResourceId %+v and the unique ID %q, want a format and CageId", got.ResourceId, got.UniqueId)
	}
}

// TestTheUniqueIdInAnArn covers a type whose ARN format has one part, which an ID of another
// name than the type's fills: that ID tells the resources apart. A name that fills it does not,
// because another resource can get the name later.
func TestTheUniqueIdInAnArn(t *testing.T) {
	t.Parallel()

	for member, want := range map[string]string{"TicketId": "TicketId", "TicketName": ""} {
		list := operation("ListCages", nil, members(listOf("Cages", text(member), text("KeeperId"))))
		in := zoo([]published.Schema{schema("Cage", "ListCages", "")}, list)
		format(in, "cage", "cage/${"+member+"}")
		plans, _ := run(t, in)
		if got := plans["Cage"]; got.ResourceId.Rule != plan.Format || got.UniqueId != want {
			t.Errorf("with the ResourceId %+v the unique ID is %q, want %q", got.ResourceId, got.UniqueId, want)
		}
	}
	list := operation("ListCages", nil, members(listOf("Cages", text("TicketId"), text("HouseId"))))
	in := zoo([]published.Schema{schema("Cage", "ListCages", "")}, list)
	format(in, "cage", "house/${HouseId}/cage/${TicketId}")
	if plans, _ := run(t, in); plans["Cage"].UniqueId != "" {
		t.Errorf("the unique ID of a cage whose ARN has two parts is %q, want none", plans["Cage"].UniqueId)
	}
}

// TestFactsThatAreRefused covers "The generator stops with an error" of the design: a schema
// that says its type has tags where nothing has them, and a hint that does not apply.
func TestFactsThatAreRefused(t *testing.T) {
	t.Parallel()

	taggable := schema("Cage", "ListCages", "")
	taggable.Taggable = true
	list := operation("ListCages", nil, members(listOf("Cages", arn(), text("OwnerId"))))
	refused(t, zoo([]published.Schema{taggable}, list), planner.ErrMiss)

	hinted := map[hints.Kind]any{
		hints.OwnerInArn: true, hints.UniqueIdField: "Serial", hints.Volatile: []string{"Weather"}, hints.Ordered: []string{"Steps"}, hints.OnlyItemsWith: "Kind",
		hints.ItemsPath: []string{"Houses"}, hints.ItemIsParent: map[string]string{"Kind": "zoo"}, hints.SameResourceAs: "AWS::Zoo::House", hints.BelongsTo: "AWS::Zoo::House", hints.CallRegion: "us-wset-2", hints.IamResource: "house", hints.ChildKey: []string{"Number"},
	}
	for kind, value := range hinted {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()

			in := zoo([]published.Schema{schema("Cage", "ListCages", "")}, list)
			addHint(t, &in, kind, "AWS::Zoo::Cage", value)
			refused(t, in, planner.ErrHint)
		})
	}
}

// TestAnAnswerThatIsAllSecret covers "Secret paths follow the model's marks" of the design:
// no path names a whole answer, so one that the model marks is refused and not stored
// unmarked.
func TestAnAnswerThatIsAllSecret(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", "GetCage")}, operation("ListCages", nil, members(listOf("Cages", arn()))),
		operation("GetCage", members(needs(arn())), members(text("Code"))),
	)
	in.Models[0].Operations[1].Output.Sensitive = true
	refused(t, in, planner.ErrMiss)
}

// TestDocuments covers "Embedded policy documents" among the decisions of the design: the
// plan names the text that can hold a JSON document.
func TestDocuments(t *testing.T) {
	t.Parallel()

	version := of("PolicyVersion", &smithy.Shape{Kind: smithy.String, Enum: []string{"1", "2"}})
	kind := of("RetentionPolicy", &smithy.Shape{Kind: smithy.String, Enum: []string{"long", "short"}})
	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", "GetCage")}, operation("ListCages", nil, members(listOf("Cages", arn(), text("Policy"), kind, version))),
		operation("GetCage", members(needs(arn())), members(text("policy"), text("PolicyName"), of("Rules", structure(text("RuleDocument"))))),
	)
	plans, _ := run(t, in)
	same(t, "the documents of the list call", plans["Cage"].List.Documents, []string{"Cages[*].Policy"})
	same(t, "the documents of the read", plans["Cage"].Reads[0].Documents, []string{"policy", "Rules.RuleDocument"})
}

// TestReadOrder covers "Reads" in part 1 of "Provider plugin code structure" in the design: the read
// named after the type comes last, unless another takes values from it.
func TestReadOrder(t *testing.T) {
	t.Parallel()

	for name, one := range map[string]struct {
		getRoom smithy.Member // the second input of GetCageRoom
		want    []string
	}{
		"behind the others":        {text("Size"), []string{"GetCageRoom", "GetCage"}},
		"before one that needs it": {needs(text("Room")), []string{"GetCage", "GetCageRoom"}},
	} {
		in := zoo(
			[]published.Schema{schema("Cage", "ListCages", "GetCage GetCageRoom")}, operation("ListCages", nil, members(listOf("Cages", arn()))),
			operation("GetCage", members(needs(arn())), members(listOf("Rooms", text("RoomId")))), operation("GetCageRoom", members(needs(arn()), one.getRoom), members(text("Code"))),
		)
		plans, _ := run(t, in)
		var got []string
		for _, read := range plans["Cage"].Reads {
			got = append(got, read.Operation)
		}
		same(t, name, got, one.want)
	}
}

// TestAskedOnlyWith covers the kind asked_only_with in the design.
func TestAskedOnlyWith(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", "GetCageLock")}, operation("ListCages", nil, members(listOf("Cages", arn(), text("Lock")))),
		operation("GetCageLock", members(needs(arn())), members(text("Code"))),
	)
	addHint(t, &in, hints.AskedOnlyWith, "zoo:GetCageLock", "Lock")
	plans, _ := run(t, in)
	if reads := plans["Cage"].Reads; len(reads) != 1 || reads[0].AskedOnlyWith != "Lock" {
		t.Errorf("the plan makes the reads %+v, want one that is asked only with a Lock", reads)
	}

	in.Hints = nil
	addHint(t, &in, hints.AskedOnlyWith, "zoo:GetCageLock", "Bolt")
	refused(t, in, planner.ErrHint)
}

// TestNotSaved covers the kind not_saved in the design.
func TestNotSaved(t *testing.T) {
	t.Parallel()

	in := zoo([]published.Schema{schema("Cage", "ListCages", "")}, operation("ListCages", nil, members(listOf("Cages", arn(), text("Link")))))
	addHint(t, &in, hints.NotSaved, "zoo:ListCages", []string{"Cages[*].Link"})
	plans, _ := run(t, in)
	same(t, "the paths", plans["Cage"].List.NotSaved, []string{"Cages[*].Link"})

	in.Hints = nil
	addHint(t, &in, hints.NotSaved, "zoo:ListCages", []string{"Cages[*].Door"})
	refused(t, in, planner.ErrHint)
}

// TestReadById covers "Reading by ID what another record names" in the design.
func TestReadById(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Film", "ListFilms", ""), schema("Cage", "ListCages", "GetCage"), schema("Bar", "ListBars", "")},
		operation("ListFilms", members(texts("Owners"), texts("FilmIds")), members(listOf("Films", text("FilmId")))),
		operation("ListCages", nil, members(listOf("Cages", arn()))), operation("GetCage", members(needs(text("CageArn"))), members(listOf("Screens", text("FilmId")))),
		operation("ListBars", nil, members(listOf("Bars", arn()))),
	)
	format(in, "film", "film/${FilmId}")
	addHint(t, &in, hints.ListInputValue, "AWS::Zoo::Film", map[string]any{"Owners": []string{"self"}})
	plans, report := run(t, in)
	same(t, "the read by ID", plans["Film"].List.ById, plan.ById{Input: "FilmIds", Member: "FilmId", NamedBy: []string{"AWS::Zoo::Cage"}})
	same(t, "the idle types", report.Idle, []string{})

	in.Schemas = in.Schemas[:1]
	_, report = run(t, in)
	same(t, "the idle types, with nothing that names one", report.Idle, []string{"AWS::Zoo::Film"})
}

// TestAChildIsAskedWhereItsParentIs covers the rule beside call_region in the design.
func TestAChildIsAskedWhereItsParentIs(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", ""), schema("CageSign", "", "GetCageSign")},
		operation("ListCages", nil, members(listOf("Cages", arn()))), operation("GetCageSign", members(needs(text("CageArn"))), members(text("Text"))),
	)
	addHint(t, &in, hints.CallRegion, "AWS::Zoo::Cage", "us-west-2")
	plans, _ := run(t, in)
	if sign := plans["CageSign"]; sign.CallRegion != "us-west-2" || !sign.Global {
		t.Errorf("the child is asked in %q, global %t, want us-west-2 and true", sign.CallRegion, sign.Global)
	}
}

// TestUnusedHint covers "a hint is used by no plan" of the design.
func TestUnusedHint(t *testing.T) {
	t.Parallel()

	in := zoo([]published.Schema{schema("Cage", "ListCages", "")}, operation("ListCages", nil, members(listOf("Cages", arn()))))
	addHint(t, &in, hints.FieldFor, "zoo:Other", "Name")
	refused(t, in, planner.ErrHint)
}

// TestMissingInputs covers step 1 of "Part 2: the generator's stages" of the design: a
// service without one of its inputs is an error, and not a service without types.
func TestMissingInputs(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(*planner.Inputs){
		"NoModel":     func(in *planner.Inputs) { in.Models = nil },
		"NoReference": func(in *planner.Inputs) { in.References = nil },
		"NoSchema":    func(in *planner.Inputs) { in.Schemas = nil },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			in := zoo([]published.Schema{schema("Cage", "ListCages", "")}, operation("ListCages", nil, members(listOf("Cages", arn()))))
			change(&in)
			refused(t, in, planner.ErrInputs)
		})
	}
}

// TestPathsOfTheReport covers "What a reviewer must not miss" in part 4 of "Provider plugin
// code structure" in the design: the report has the volatile, the ordered and the secret paths
// of each type with any, and no entry for another.
func TestPathsOfTheReport(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", ""), schema("Pond", "ListPonds", ""), schema("Tree", "ListTrees", "")},
		operation("ListCages", nil, members(listOf("Cages", arn(), of("Code", &smithy.Shape{Kind: smithy.String, Sensitive: true})))),
		operation("ListPonds", nil, members(listOf("Ponds", arn(), text("Depth")))), operation("ListTrees", nil, members(listOf("Trees", arn(), texts("Rings")))),
	)
	addHint(t, &in, hints.Volatile, "AWS::Zoo::Pond", []string{"Depth"})
	addHint(t, &in, hints.Ordered, "AWS::Zoo::Tree", []string{"Rings"})
	_, report := run(t, in)
	same(t, "the paths", report.Paths, map[string]planner.Paths{
		"AWS::Zoo::Cage": {Secret: map[string][]string{"ListCages": {"Cages[*].Code"}}}, "AWS::Zoo::Pond": {Volatile: []string{"Depth"}}, "AWS::Zoo::Tree": {Ordered: []string{"Rings"}},
	})
}

// TestTagsThatNoOneCallGives covers the same where the call for the tags is not to be found: the
// tags of the listed item can be empty with no error, so the generator stops. A denied call is
// noted in the report.
func TestTagsThatNoOneCallGives(t *testing.T) {
	t.Parallel()

	list := operation("ListIronCages", nil, members(listOf("IronCages", arn(), text("Serial"), tags("Tags"))))
	ofTags := func(name, input string) *smithy.Operation {
		return operation(name, members(needs(text(input))), members(tags("Tags")))
	}
	cages := []published.Schema{schema("IronCage", "ListIronCages", "")}
	refused(t, zoo(cages, list, ofTags("ListCageTags", "Color")), planner.ErrMiss)
	refused(t, zoo(cages, list, ofTags("ListCageTags", "Serial"), ofTags("ListIronCageTags", "Serial")), planner.ErrMiss)

	in := zoo(cages, list, ofTags("ListCageTags", "Serial"))
	in.Denied = []hints.Denied{{Operation: "zoo:ListCageTags"}}
	plans, report := run(t, in)
	if got := plans["IronCage"]; got.Tags != "Tags" || len(got.Reads) != 0 {
		t.Errorf("with the call denied the tags are at %q and the reads are %+v, want Tags and none", got.Tags, got.Reads)
	}
	same(t, "the denied calls", report.Denied, map[string][]string{"AWS::Zoo::IronCage": {"zoo:listcagetags"}})
}

// TestTagsThatTheListLeavesOut covers "Tags" among the facts of a plan in the design. IAM's list
// calls have a member for tags and leave it empty, and what reads the tags is a read whose
// input is optional, or a call for the tags alone.
func TestTagsThatTheListLeavesOut(t *testing.T) {
	t.Parallel()

	tags := tags("Tags")
	list := operation("ListIronCages", nil, members(listOf("IronCages", arn(), text("CageName"), text("Serial"), tags)))
	ofTags := operation("ListCageTags", members(needs(text("Serial"))), members(tags))
	cage := operation("GetIronCage", members(text("CageName")), members(of("IronCage", structure(arn(), tags))))
	for _, one := range []struct {
		name  string
		reads []*smithy.Operation
		read  string // the read handler's action
		want  string
		input string // the input of the one read, which the item's member of that name gives
	}{
		{name: "AReadWhoseInputIsOptional", reads: []*smithy.Operation{cage, ofTags}, read: "GetIronCage", want: "GetIronCage.IronCage.Tags", input: "CageName"},
		{name: "ACallForTheTags", reads: []*smithy.Operation{ofTags}, want: "ListCageTags.Tags", input: "Serial"},
		{name: "ACallForTheTagsOfAnotherType", reads: []*smithy.Operation{operation("ListFilmTags", members(needs(text("Serial"))), members(tags))}, want: "Tags"},
		{name: "ACallForTheTagsOfAll", reads: []*smithy.Operation{operation("ListCageTags", members(text("Color")), members(tags))}, want: "Tags"},
		{name: "AReadThatNamesNothingOfTheItem", reads: []*smithy.Operation{operation("GetIronCage", members(text("Color")), cage.Output.Members)}, read: "GetIronCage", want: "Tags"},
		{name: "AReadOfSeveral", reads: []*smithy.Operation{operation("DescribeIronCage", members(text("CageName")), members(listOf("Doors", arn(), tags)))}, read: "DescribeIronCage", want: "Tags"},
	} {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			plans, _ := run(t, zoo([]published.Schema{schema("IronCage", "ListIronCages", one.read)}, append(one.reads, list)...))
			got := plans["IronCage"]
			if got.Tags != one.want {
				t.Errorf("the tags are at %q, want %q", got.Tags, one.want)
			}
			if one.input == "" {
				if len(got.Reads) != 0 {
					t.Errorf("the plan makes the reads %+v, want none", got.Reads)
				}
				return
			}
			if len(got.Reads) != 1 || got.Reads[0].Inputs[one.input].From != plan.FromItem || got.Reads[0].Inputs[one.input].Path != one.input {
				t.Fatalf("the plan makes the reads %+v, want one that takes %s from the item", got.Reads, one.input)
			}
			if want := "zoo:" + one.reads[0].Name; got.Reads[0].Action != want {
				t.Errorf("the read needs the action %q, want %q", got.Reads[0].Action, want)
			}
		})
	}
}

// TestPageSize covers the row "List" of the table of what a plan holds, under "Provider plugin
// code structure" in the design.
func TestPageSize(t *testing.T) {
	t.Parallel()

	number := func(name string, highest int64) smithy.Member {
		return smithy.Member{Name: name, Shape: &smithy.Shape{Kind: smithy.Integer, Max: highest}}
	}
	for name, one := range map[string]struct {
		named string
		input smithy.Member
		want  *plan.PageSize
	}{
		"the model names it":        {"Most", number("Most", 50), &plan.PageSize{Input: "Most", Size: 50}},
		"the model names none":      {"", number("MaxResults", 1000), &plan.PageSize{Input: "MaxResults", Size: 100}},
		"the model has no limit":    {"Most", number("Most", 0), nil},
		"another number":            {"", number("Floor", 3), nil},
		"no such member is in here": {"Most", number("MaxResults", 9), nil},
	} {
		list := operation("ListCages", members(one.input), members(listOf("Cages", arn())))
		list.SizeInput = one.named
		plans, _ := run(t, zoo([]published.Schema{schema("Cage", "ListCages", "")}, list))
		if got := plans["Cage"].List.PageSize; !reflect.DeepEqual(got, one.want) {
			t.Errorf("%s: the plan has the page size %+v, want %+v", name, got, one.want)
		}
	}
}

package planner_test

import (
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

// TestFactsThatAreRefused covers "The generator stops with an error" of the design: a schema
// that says its type has tags where nothing has them, and a hint that does not apply.
func TestFactsThatAreRefused(t *testing.T) {
	t.Parallel()

	taggable := schema("Cage", "ListCages", "")
	taggable.Taggable = true
	list := operation("ListCages", nil, members(listOf("Cages", arn(), text("OwnerId"))))
	refused(t, zoo([]published.Schema{taggable}, list), planner.ErrMiss)

	hinted := map[hints.Kind]any{
		hints.OwnerInArn: true, hints.UniqueIdField: "Serial", hints.Volatile: []string{"Weather"}, hints.OnlyItemsWith: "Kind",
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
// code structure" in the design: the report has the volatile and the secret paths of each
// type with any, and no entry for another.
func TestPathsOfTheReport(t *testing.T) {
	t.Parallel()

	in := zoo(
		[]published.Schema{schema("Cage", "ListCages", ""), schema("Pond", "ListPonds", ""), schema("Tree", "ListTrees", "")},
		operation("ListCages", nil, members(listOf("Cages", arn(), of("Code", &smithy.Shape{Kind: smithy.String, Sensitive: true})))),
		operation("ListPonds", nil, members(listOf("Ponds", arn(), text("Depth")))), operation("ListTrees", nil, members(listOf("Trees", arn()))),
	)
	addHint(t, &in, hints.Volatile, "AWS::Zoo::Pond", []string{"Depth"})
	_, report := run(t, in)
	same(t, "the paths", report.Paths, map[string]planner.Paths{
		"AWS::Zoo::Cage": {Secret: map[string][]string{"ListCages": {"Cages[*].Code"}}}, "AWS::Zoo::Pond": {Volatile: []string{"Depth"}},
	})
}

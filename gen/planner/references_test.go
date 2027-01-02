package planner_test

import (
	"slices"
	"testing"

	"github.com/icearp/disco-aws/gen/hints"
	"github.com/icearp/disco-aws/gen/planner"
	"github.com/icearp/disco-aws/gen/published"
	"github.com/icearp/disco-aws/gen/smithy"
)

// referring returns the inputs for an Animal with some members beside its own, and for what
// the members can name: a Cage, a GoldenCage without a unique ID, a FeedGroup whose unique ID
// is called GroupId, a Dish whose unique ID has a name of two words, and a Keeper, which is listed once in an account.
func referring(t *testing.T, some ...smithy.Member) planner.Inputs {
	t.Helper()

	animal := append(members(text("AnimalArn"), text("AnimalId")), some...)
	in := zoo(
		[]published.Schema{
			schema("Animal", "ListAnimals", "GetDiet"), schema("Cage", "ListCages", ""), schema("GoldenCage", "ListGoldenCages", ""),
			schema("FeedGroup", "ListFeedGroups", ""), schema("Keeper", "ListKeepers", ""), schema("Dish", "ListDishes", ""),
		},
		operation("ListAnimals", nil, members(listOf("Animals", animal...))),
		operation("GetDiet", members(needs(text("AnimalId"))), members(listOf("Meals", text("ServedInCageId")))),
		operation("ListCages", nil, members(listOf("Cages", text("CageArn"), text("CageId")))),
		operation("ListGoldenCages", nil, members(listOf("GoldenCages", text("GoldenCageArn")))),
		operation("ListFeedGroups", nil, members(listOf("FeedGroups", text("FeedGroupArn"), text("GroupId")))),
		operation("ListDishes", nil, members(listOf("Dishes", text("DishArn"), text("WaterBowlId")))),
		operation("ListKeepers", nil, members(listOf("Keepers", text("KeeperArn"), text("KeeperId")))),
	)
	addHint(t, &in, hints.CallRegion, "AWS::Zoo::Keeper", "us-west-2")
	addHint(t, &in, hints.UniqueIdField, "AWS::Zoo::FeedGroup", "GroupId")
	addHint(t, &in, hints.UniqueIdField, "AWS::Zoo::Dish", "WaterBowlId")
	return in
}

// TestReferencePaths covers "Relationships" in part 3 of "Provider plugin code structure" in the design: a member
// that is named after a type's unique ID holds the ID of a resource of that type.
func TestReferencePaths(t *testing.T) {
	t.Parallel()

	const inRead = "GetDiet.Meals[*].ServedInCageId"
	number := smithy.Member{Name: "CageId", Shape: &smithy.Shape{Kind: smithy.Integer}}
	self := &smithy.Shape{Kind: smithy.Structure}
	self.Members = members(text("CageId"), of("Inner", self))
	cases := []struct {
		name string
		some []smithy.Member
		want []string
	}{
		{"TheIdOfAType", members(text("CageId")), []string{"CageId"}},
		{"WithAWordBefore", members(text("SpareCageId"), text("SpareCAGEId")), []string{"SpareCAGEId", "SpareCageId"}},
		{"NoWordOfItsOwn", members(text("UncageId"), text("CageIdea"), text("Cage")), nil},
		{"AListOfIds", members(texts("SpareCageIds"), texts("CageId"), texts("CageIdes")), []string{"CageId[*]", "SpareCageIds[*]"}},
		{"TextThatIsNamedLikeAList", members(text("SpareCageIds")), nil},
		{"InAStructureAndAList", members(of("Home", structure(text("CageId"))), listOf("Past", text("CageId"))), []string{"Home.CageId", "Past[*].CageId"}},
		{"InItself", members(of("Nest", self)), []string{"Nest.CageId"}},
		{"NoText", members(number), nil},
		{"ATypeWithoutAUniqueId", members(text("GoldenCageId")), nil},
		{"ATypeThatIsListedElsewhere", members(text("KeeperId")), nil},
		{"AnotherNameOfTheId", members(text("GroupId"), text("FeedGroupId")), []string{"FeedGroupId", "GroupId"}},
		{"AWordBeforeAnotherName", members(text("AgeGroupId")), nil},
		{"AWordBeforeAnotherNameOfTwoWords", members(text("SpareWaterBowlId"), text("SparewaterBowlId")), []string{"SpareWaterBowlId"}},
		{"TheArnIsBesideTheId", members(listOf("Groups", text("Arn"), text("GroupId")), listOf("Homes", text("Arn"), text("CageId"))), nil},
		{"AnotherOfTheSameType", members(text("MotherAnimalId")), []string{"MotherAnimalId"}},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			plans, _ := run(t, referring(t, one.some...))
			want := slices.Sorted(slices.Values(append(slices.Clone(one.want), inRead)))
			if got := plans["Animal"].References; !slices.Equal(got, want) {
				t.Errorf("the reference paths are %q, want %q", got, want)
			}
		})
	}
}

// TestReferencesOfAnotherService covers a name that only the type's own service uses: another
// service can call something else so, as a Kafka consumer group has a GroupId. The name with
// the type in it is the same everywhere.
func TestReferencesOfAnotherService(t *testing.T) {
	t.Parallel()

	in := referring(t)
	in.Services = append(in.Services, planner.Service{Namespace: "AWS::Park::", Prefix: "park"})
	in.Schemas = append(in.Schemas, published.Schema{Type: "AWS::Park::Bench", Handlers: map[string][]string{"list": {"park:ListBenches"}}})
	list := operation("ListBenches", nil, members(listOf("Benches", text("BenchArn"), text("GroupId"), text("FeedGroupId"), text("CageId"))))
	list.Service = "park"
	in.Models = append(in.Models, &smithy.Model{Service: "park", SigningName: "park", Operations: []*smithy.Operation{list}})
	in.References = append(in.References, &published.Reference{
		Service: "park", Formats: map[string][]string{"none": nil}, Actions: []published.Action{{Name: "park:ListBenches"}},
	})
	plans, _ := run(t, in)
	if got, want := plans["AWS::Park::Bench"].References, []string{"CageId", "FeedGroupId"}; !slices.Equal(got, want) {
		t.Errorf("the reference paths are %q, want %q", got, want)
	}
}

// TestReferencesBetweenGlobalTypes covers the other side of the scope: the core finds a resource
// in no Region from another in none.
func TestReferencesBetweenGlobalTypes(t *testing.T) {
	t.Parallel()

	in := referring(t, text("KeeperId"), text("CageId"))
	addHint(t, &in, hints.CallRegion, "AWS::Zoo::Animal", "us-west-2")
	plans, _ := run(t, in)
	if got := plans["Animal"].References; !slices.Equal(got, []string{"KeeperId"}) {
		t.Errorf("the reference paths are %q, want the keeper's alone", got)
	}
}

// TestReferencesByHint covers the hint that says of a member whether it holds a unique ID, where
// its name says something else, and the words in its place that are none.
func TestReferencesByHint(t *testing.T) {
	t.Parallel()

	door := text("DoorId")
	path := structure(text("Gate"), text("CageId"), door)
	path.Name = "Path"
	in := referring(t, of("Way", path), text("CageId"))
	addHint(t, &in, hints.HoldsId, "zoo:Path:Gate", hints.Holding{Holds: true, Except: []string{"local"}})
	addHint(t, &in, hints.HoldsId, "zoo:Path:CageId", hints.Holding{})
	plans, report := run(t, in)
	got := plans["Animal"]
	if want := []string{"CageId", "GetDiet.Meals[*].ServedInCageId", "Way.Gate"}; !slices.Equal(got.References, want) || !slices.Equal(got.Placeholders, []string{"local"}) {
		t.Errorf("the reference paths are %q, and the words that are no ID %q, want %q and local", got.References, got.Placeholders, want)
	}
	if !slices.Equal(report.IdsLeftOut, []string{"DoorId"}) {
		t.Errorf("the report has %q, want the door's alone: a hint has settled the other", report.IdsLeftOut)
	}
}

// TestAHintForNoText covers a hint for a member that can hold no ID: its path would lead nowhere.
func TestAHintForNoText(t *testing.T) {
	t.Parallel()

	home := structure(of("Gate", structure(text("Name"))))
	home.Name = "Home"
	in := referring(t, of("Home", home))
	addHint(t, &in, hints.HoldsId, "zoo:Home:Gate", hints.Holding{Holds: true})
	refused(t, in, planner.ErrHint)
}

// TestAHintOnTheReadOfAnotherService covers the service in a hint's target: that of the call that
// gives the member, which need not be that of the type's list call.
func TestAHintOnTheReadOfAnotherService(t *testing.T) {
	t.Parallel()

	in := referring(t)
	meal := structure(text("Bowl"))
	meal.Name = "Meal"
	diet := operation("GetDiet", members(needs(text("AnimalId"))), members(of("Meal", meal)))
	diet.Service = "zoofood"
	in.Models[0].Operations = slices.DeleteFunc(in.Models[0].Operations, func(one *smithy.Operation) bool { return one.Name == "GetDiet" })
	in.Models = append(in.Models, &smithy.Model{Service: "zoofood", SigningName: "zoo", Operations: []*smithy.Operation{diet}})
	addHint(t, &in, hints.HoldsId, "zoofood:Meal:Bowl", hints.Holding{Holds: true})
	plans, _ := run(t, in)
	if got := plans["Animal"].References; !slices.Equal(got, []string{"GetDiet.Meal.Bowl"}) {
		t.Errorf("the reference paths are %q, want the bowl's alone", got)
	}
}

// TestIdsLeftOut covers the line in the report for each name that looks like an ID, or that
// names a type and has no Id at its end, and is no reference. A reader of a regeneration then
// sees what has no edge.
func TestIdsLeftOut(t *testing.T) {
	t.Parallel()

	_, report := run(t, referring(t, text("CageId"), text("GoldenCageId"), texts("TicketIds"), listOf("Groups", text("Arn"), text("GroupId")), text("Name"), texts("SpareCages"), text("CageIdentifier"), text("GoldenCage"), texts("Keepers")))
	if got, want := report.IdsLeftOut, []string{"CageIdentifier", "GoldenCageId", "Keepers", "SpareCages", "TicketIds"}; !slices.Equal(got, want) {
		t.Errorf("the report has %q, want %q", got, want)
	}
}

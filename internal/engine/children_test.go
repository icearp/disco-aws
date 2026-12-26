package engine_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/engine"
	"github.com/icearp/disco-aws/internal/plan"
)

const (
	northArn = "arn:aws:zoo::" + account + ":house/north"
	southArn = "arn:aws:zoo::" + account + ":house/south"
)

// houses are the parents that an earlier unit listed.
func houses() []engine.Listed {
	return []engine.Listed{
		{Id: northArn, Item: engine.Object{"HouseName": "north"}, Inputs: engine.Object{"Zoo": "z1"}},
		{Id: southArn, Item: engine.Object{"HouseName": "south"}, Inputs: engine.Object{"Zoo": "z2"}},
	}
}

// inHouses is the plan of a cage that is listed under a house.
func inHouses(reads ...plan.Call) *plan.Plan {
	p := cages(reads...)
	p.List.Inputs = map[string]plan.Binding{"House": {From: plan.FromParent, Type: "AWS::Zoo::House", Path: "HouseName"}}
	return p
}

// children scans a plan whose parents are the houses.
func children(t *testing.T, p *plan.Plan, all bool, s *service) (found []plugin.Resource, complete bool, err error) {
	t.Helper()

	parents := func(resourceType string) ([]engine.Listed, bool) {
		if resourceType != "AWS::Zoo::House" {
			t.Errorf("the engine asked for the parents of the type %s", resourceType)
		}
		return houses(), all
	}
	return scanEnv(t, p, engine.Env{Unit: plugin.Unit{PartitionId: "aws", SubAccountId: account, RegionId: "us-east-1"}, Parents: parents, Calls: s.call, Classify: classify})
}

// TestChildren covers "Children" among the engine's rules in part 3 of "Provider plugin code
// structure" in the design, and "Parent of a child" among its decisions.
func TestChildren(t *testing.T) {
	t.Parallel()

	get := read("GetCage", map[string]plan.Binding{
		"House": {From: plan.FromParent, Type: "AWS::Zoo::House", Path: "HouseName"},
		"Zoo":   {From: plan.FromParent, Type: "AWS::Zoo::House", Parameter: "Zoo"},
	})
	north, south := answer(listed(leo())), answer(listed(maya()))
	for name, one := range map[string]struct {
		part         bool // not every parent was listed
		north, south []page
		want         []string // each resource with its parent
		complete     bool
		err          error
	}{
		"each parent":                   {north: north, south: south, want: []string{leoArn, northArn, mayaArn, southArn}, complete: true},
		"parents that are not all":      {part: true, north: north, south: south, want: []string{leoArn, northArn, mayaArn, southArn}},
		"a parent that is gone":         {north: fails(errGone), south: south, want: []string{mayaArn, southArn}, complete: true},
		"a parent with no such setting": {north: fails(errNone), south: south, want: []string{mayaArn, southArn}, complete: true},
		"a parent that is refused":      {north: fails(errDenied), south: south, want: []string{mayaArn, southArn}, err: plugin.ErrAccessDenied},
		"a broken service":              {north: fails(errOther), south: south, err: plugin.ErrUnavailable},
		"refused, then broken":          {north: fails(errDenied), south: fails(errOther), err: plugin.ErrAccessDenied},
		"broken, after a refusal":       {north: fails(errDenied), south: fails(errOther), err: plugin.ErrUnavailable},
		"two that are refused":          {north: fails(errDenied), south: fails(errDenied), err: plugin.ErrAccessDenied},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			found, complete, err := children(t, inHouses(get), !one.part, &service{pages: map[string][]page{
				"ListCages House=north": one.north, "ListCages House=south": one.south,
				"GetCage House=north Name=leo Zoo=z1": answer(engine.Object{"Lock": "a"}), "GetCage House=south Name=maya Zoo=z2": answer(engine.Object{"Lock": "b"}),
			}})
			var got []string
			for _, resource := range found {
				got = append(got, resource.ResourceId, resource.ParentResourceId)
				if properties(t, resource)["GetCage"] == nil {
					t.Errorf("%s has no answer of GetCage, whose inputs are the parent's", resource.ResourceId)
				}
			}
			if !slices.Equal(got, one.want) || complete != one.complete || !errors.Is(err, one.err) {
				t.Errorf("Run gave %q, complete %t and the error %v, want %q, %t and %v", got, complete, err, one.want, one.complete, one.err)
			}
		})
	}
}

// TestDerivedId covers "Derived ID" under "Resource identity" in the design, and "Account-level
// settings" below it.
func TestDerivedId(t *testing.T) {
	t.Parallel()

	const root = "arn:aws:iam::" + account + ":root"
	under := []string{"AWS::Zoo::House"}
	for name, one := range map[string]struct {
		rule       plan.ResourceId
		ownList    bool // the list call takes no parent
		item       engine.Object
		id, parent string // empty for an error
	}{
		"a key":                 {rule: plan.ResourceId{Parents: under, Key: []string{"Row", "Place.Column"}}, item: engine.Object{"Row": "a;b", "Place": engine.Object{"Column": int64(7)}}, id: "disco:AWS::Zoo::Cage;Row=a%3Bb;Column=7@" + northArn, parent: northArn},
		"a truth value":         {rule: plan.ResourceId{Parents: under, Key: []string{"Open"}}, item: engine.Object{"Open": true}, id: "disco:AWS::Zoo::Cage;Open=true@" + northArn, parent: northArn},
		"no key":                {rule: plan.ResourceId{Parents: under}, item: engine.Object{"Row": "a"}, id: "disco:AWS::Zoo::Cage@" + northArn, parent: northArn},
		"a part left out":       {rule: plan.ResourceId{Parents: under, Key: []string{"Row", "Column"}, MayBeAbsent: []string{"Row", "Column"}}, item: engine.Object{"Row": "a"}, id: "disco:AWS::Zoo::Cage;Row=a;Column=@" + northArn, parent: northArn},
		"every part left out":   {rule: plan.ResourceId{Parents: under, Key: []string{"Row"}, MayBeAbsent: []string{"Row"}}, item: engine.Object{}},
		"a part that has to be": {rule: plan.ResourceId{Parents: under, Key: []string{"Row"}}, item: engine.Object{}},
		"a part that is a list": {rule: plan.ResourceId{Parents: under, Key: []string{"Row"}}, item: engine.Object{"Row": []engine.Value{"a"}}},
		"named by a member":     {ownList: true, rule: plan.ResourceId{Parents: under, ParentMember: "HouseName", Key: []string{"Row"}}, item: engine.Object{"HouseName": "south", "Row": "a"}, id: "disco:AWS::Zoo::Cage;Row=a@" + southArn, parent: southArn},
		"of the account":        {ownList: true, rule: plan.ResourceId{Key: []string{"Row"}}, item: engine.Object{"Row": "a"}, id: "disco:AWS::Zoo::Cage;Region=us-east-1;Row=a@" + root, parent: root},
	} {
		p := inHouses()
		if one.ownList {
			p = cages()
		}
		one.rule.Rule = plan.Derived
		p.ResourceId = one.rule
		pages := answer(listed(one.item))
		found, complete, err := children(t, p, true, &service{pages: map[string][]page{"ListCages": pages, "ListCages House=north": pages, "ListCages House=south": answer(listed())}})
		if one.id == "" {
			if !errors.Is(err, engine.ErrPlan) || complete {
				t.Errorf("%s: Run gave complete %t and the error %v, want engine.ErrPlan", name, complete, err)
			}
			continue
		}
		if err != nil || len(found) != 1 || found[0].ResourceId != one.id || found[0].ParentResourceId != one.parent {
			t.Errorf("%s: Run gave %+v and the error %v, want %q under %q", name, found, err, one.id, one.parent)
		}
	}
}

// TestDerivedIdOfAGlobalType covers a setting of the account that no Region has.
func TestDerivedIdOfAGlobalType(t *testing.T) {
	t.Parallel()

	p := cages()
	p.ResourceId = plan.ResourceId{Rule: plan.Derived, Key: []string{"Row"}}
	s := &service{pages: map[string][]page{"ListCages": answer(listed(engine.Object{"Row": "a"}))}}
	found, _, err := scanEnv(t, p, engine.Env{Unit: plugin.Unit{PartitionId: "aws", SubAccountId: account}, Calls: s.call, Classify: classify})
	if want := "disco:AWS::Zoo::Cage;Row=a@arn:aws:iam::" + account + ":root"; err != nil || len(found) != 1 || found[0].ResourceId != want {
		t.Errorf("Run gave %+v and the error %v, want %s", found, err, want)
	}
}

// TestAnItemWithoutItsParent covers a parent that is not among those listed: the other items
// are recorded, and the unit does not claim to be whole.
func TestAnItemWithoutItsParent(t *testing.T) {
	t.Parallel()

	p := cages()
	p.ResourceId = plan.ResourceId{Rule: plan.Derived, Parents: []string{"AWS::Zoo::House"}, ParentMember: "HouseName", Key: []string{"Row"}}
	items := answer(listed(engine.Object{"HouseName": "east", "Row": "a"}, engine.Object{"HouseName": "south", "Row": "b"}))
	found, complete, err := children(t, p, true, &service{pages: map[string][]page{"ListCages": items}})
	if err != nil && strings.Contains(err.Error(), "east") {
		t.Errorf("the error %v holds a value of the item", err)
	}
	if len(found) != 1 || found[0].ParentResourceId != southArn || complete || !errors.Is(err, engine.ErrNoParent) {
		t.Errorf("Run gave %+v, complete %t and the error %v, want the cage in the south, false and engine.ErrNoParent", found, complete, err)
	}
}

// TestNoItemsAndNotEveryParent covers a unit that lists nothing while its parents are not all
// listed: the call may leave out items of a parent that is not known.
func TestNoItemsAndNotEveryParent(t *testing.T) {
	t.Parallel()

	p := cages()
	p.ResourceId = plan.ResourceId{Rule: plan.Derived, Parents: []string{"AWS::Zoo::House"}, ParentMember: "HouseName", Key: []string{"Row"}}
	found, complete, err := children(t, p, false, &service{pages: map[string][]page{"ListCages": answer(listed())}})
	if len(found) > 0 || complete || err != nil {
		t.Errorf("Run gave %+v, complete %t and the error %v, want nothing, false and no error", found, complete, err)
	}
}

// TestAParentWithoutTheInput covers a parent that lacks what the list call asks with.
func TestAParentWithoutTheInput(t *testing.T) {
	t.Parallel()

	p := inHouses()
	p.List.Inputs["House"] = plan.Binding{From: plan.FromParent, Type: "AWS::Zoo::House", Path: "Number"}
	if found, complete, err := children(t, p, true, &service{pages: map[string][]page{"ListCages": answer(listed(leo()))}}); len(found) > 0 || complete || !errors.Is(err, engine.ErrPlan) {
		t.Errorf("Run gave %+v, complete %t and the error %v, want engine.ErrPlan", found, complete, err)
	}
}

// TestKeep covers what the session keeps of a parent: its ID, the item and the inputs of the
// call that listed it.
func TestKeep(t *testing.T) {
	t.Parallel()

	var kept []engine.Listed
	s := &service{pages: map[string][]page{"ListCages House=north": answer(listed(leo())), "ListCages House=south": answer(listed())}}
	_, _, err := scanEnv(t, inHouses(), engine.Env{
		Unit: plugin.Unit{SubAccountId: account}, Calls: s.call, Classify: classify,
		Parents: func(string) ([]engine.Listed, bool) { return houses(), true },
		Keep:    func(one engine.Listed) { kept = append(kept, one) },
	})
	want := []engine.Listed{{Id: leoArn, Item: leo(), Inputs: engine.Object{"House": "north"}, Read: engine.Object{}}}
	if err != nil || !reflect.DeepEqual(kept, want) {
		t.Errorf("Run kept %+v and gave the error %v, want %+v", kept, err, want)
	}
}

// TestZone covers "AvailabilityZone" in rule 3 of part 3 of the same part of the design.
func TestZone(t *testing.T) {
	t.Parallel()

	for name, one := range map[string]struct {
		item engine.Object
		want string
	}{
		"one":              {item: engine.Object{"Zone": "a"}, want: "a"},
		"a list of one":    {item: engine.Object{"Place": engine.Object{"Zones": []engine.Value{"a"}}}, want: "a"},
		"the same twice":   {item: engine.Object{"Zone": "a", "Place": engine.Object{"Zones": []engine.Value{"a", "a"}}}, want: "a"},
		"two":              {item: engine.Object{"Zone": "a", "Place": engine.Object{"Zones": []engine.Value{"b"}}}},
		"none":             {item: engine.Object{}},
		"an empty text":    {item: engine.Object{"Zone": ""}},
		"one and an empty": {item: engine.Object{"Zone": "", "Place": engine.Object{"Zones": []engine.Value{"b"}}}, want: "b"},
	} {
		p := cages()
		p.Zones = []string{"Zone", "Place.Zones"}
		one.item["Arn"] = leoArn
		found, _, err := scan(t, p, &service{pages: map[string][]page{"ListCages": answer(listed(one.item))}})
		if err != nil || len(found) != 1 || found[0].AvailabilityZone != one.want {
			t.Errorf("%s: Run gave %+v and the error %v, want the zone %q", name, found, err, one.want)
		}
	}
}

// TestOneAnswer covers a list call whose whole answer is one resource, and inputs that say where
// the scan unit is.
func TestOneAnswer(t *testing.T) {
	t.Parallel()

	p := inHouses()
	p.List.Items = nil
	p.List.Inputs["Account"] = plan.Binding{From: plan.FromScanUnit, Path: "Account"}
	p.ResourceId = plan.ResourceId{Rule: plan.Derived, Parents: []string{"AWS::Zoo::House"}}
	s := &service{pages: map[string][]page{"ListCages Account=" + account + " House=north": answer(engine.Object{"Rules": "none"}), "ListCages Account=" + account + " House=south": fails(errGone)}}
	found, complete, err := children(t, p, true, s)
	if err != nil || !complete || len(found) != 1 || found[0].ResourceId != "disco:AWS::Zoo::Cage@"+northArn {
		t.Errorf("Run gave %+v, complete %t and the error %v, want the rules of the house in the north", found, complete, err)
	}
	if got := properties(t, found[0]); got["Rules"] != "none" {
		t.Errorf("the properties are %v, want the answer itself", got)
	}

	for _, one := range []struct {
		out  engine.Object
		want int
	}{
		{engine.Object{"Policy": engine.Object{"Now": engine.Object{}, "Then": []engine.Value{engine.Object{}}}}, 0},
		{engine.Object{"Policy": engine.Object{"Now": engine.Object{}, "Then": []engine.Value{engine.Object{"Text": ""}}}}, 1},
	} {
		s.pages["ListCages Account="+account+" House=north"] = answer(one.out)
		found, complete, err = children(t, p, true, s)
		if err != nil || !complete || len(found) != one.want {
			t.Errorf("for the answer %v Run gave %+v, complete %t and the error %v, want %d resources", one.out, found, complete, err, one.want)
		}
	}

	p.List.Inputs["Region"] = plan.Binding{From: plan.FromScanUnit, Path: "Region"}
	_, _, err = scanEnv(t, p, engine.Env{Unit: plugin.Unit{SubAccountId: account}, Calls: s.call, Classify: classify, Parents: func(string) ([]engine.Listed, bool) { return houses(), true }})
	if !errors.Is(err, engine.ErrPlan) {
		t.Errorf("a global unit gave the error %v for the input Region, want engine.ErrPlan", err)
	}
}

// TestSeveralKindsOfParent covers a type whose resources are listed under a parent of any of
// several types, one of which has a list call of its own.
func TestSeveralKindsOfParent(t *testing.T) {
	t.Parallel()

	p := cages()
	p.List.Items = nil
	p.ResourceId = plan.ResourceId{Rule: plan.Derived, Parents: []string{"AWS::Zoo::House", "AWS::Zoo::Tent", "AWS::Zoo::Pond"}}
	p.List.Inputs = map[string]plan.Binding{
		"Account": {From: plan.FromScanUnit, Path: "Account"},
		"Of": {From: plan.FromParents, Parents: []plan.Parent{
			{Type: "AWS::Zoo::House"},
			{Type: "AWS::Zoo::Tent", Path: "Number"},
			{Type: "AWS::Zoo::Pond", Input: "pond", Call: &plan.List{Service: "zoo", Operation: "ListFish", Items: []string{"Fish"}}},
		}},
	}
	parents := func(resourceType string) ([]engine.Listed, bool) {
		return map[string][]engine.Listed{
			"AWS::Zoo::House": {{Id: northArn, Item: engine.Object{}}},
			"AWS::Zoo::Tent":  {{Id: "tent", Item: engine.Object{"Number": "7"}}},
			"AWS::Zoo::Pond":  {{Id: "pond", Item: engine.Object{}}},
		}[resourceType], resourceType != "AWS::Zoo::Tent"
	}
	s := &service{pages: map[string][]page{
		"ListCages Account=" + account + " Of=" + northArn: answer(leo()), "ListCages Account=" + account + " Of=7": fails(errGone), "ListFish pond=pond": answer(engine.Object{"Fish": []engine.Value{maya()}}),
	}}
	found, complete, err := scanEnv(t, p, engine.Env{Unit: plugin.Unit{SubAccountId: account}, Parents: parents, Calls: s.call, Classify: classify})
	if err != nil || complete || len(found) != 2 || found[0].ParentResourceId != northArn || found[1].ParentResourceId != "pond" {
		t.Errorf("Run gave %+v, complete %t and the error %v, want one under the house and one under the pond, and no claim, because the tents are not all", found, complete, err)
	}
	if want := []string{"ListCages Account=" + account + " Of=" + northArn, "ListCages Account=" + account + " Of=7", "ListFish pond=pond"}; !slices.Equal(s.asked, want) {
		t.Errorf("the engine asked for %q, want %q", s.asked, want)
	}
}

// TestValuesOfACall covers a list call that is made once for each item of another list call,
// whose items are no resources of their own, and a read that takes the same value.
func TestValuesOfACall(t *testing.T) {
	t.Parallel()

	from := plan.Binding{From: plan.FromCall, Path: "Kind", Call: &plan.List{Service: "zoo", Operation: "ListKinds", Items: []string{"Kinds"}}}
	p := cages(read("GetCage", map[string]plan.Binding{"OfKind": from}))
	p.List.Inputs = map[string]plan.Binding{"Kind": from}
	kinds := []page{{out: engine.Object{"Kinds": []engine.Value{engine.Object{"Kind": "cat"}}}}, {out: engine.Object{"Kinds": []engine.Value{engine.Object{"Kind": "owl"}, engine.Object{"Kind": "bat"}}}}}
	got := func(pages map[string][]page) ([]plugin.Resource, bool, error) {
		return scan(t, p, &service{pages: pages})
	}
	found, complete, err := got(map[string][]page{
		"ListKinds": kinds, "ListCages Kind=cat": answer(listed(leo())), "ListCages Kind=owl": answer(listed(maya())), "ListCages Kind=bat": fails(errGone),
		"GetCage Name=leo OfKind=cat": answer(engine.Object{"Size": "big"}), "GetCage Name=maya OfKind=owl": answer(engine.Object{"Size": "small"}),
	})
	if err != nil || !complete || len(found) != 2 || properties(t, found[1])["GetCage"] == nil || found[0].ParentResourceId != "" {
		t.Errorf("Run gave %+v, complete %t and the error %v, want two cages, each with its read and no parent", found, complete, err)
	}
	found, complete, err = got(map[string][]page{
		"ListKinds": kinds, "ListCages Kind=cat": fails(errDenied), "ListCages Kind=owl": answer(listed(maya())), "ListCages Kind=bat": answer(listed()), "GetCage Name=maya OfKind=owl": answer(engine.Object{}),
	})
	if len(found) != 1 || complete || !errors.Is(err, plugin.ErrAccessDenied) {
		t.Errorf("Run gave %+v, complete %t and the error %v where it may not list one kind, want the cage of another and plugin.ErrAccessDenied", found, complete, err)
	}
	for name, one := range map[string]struct {
		pages []page
		want  error
	}{
		"a refused call":           {fails(errDenied), plugin.ErrAccessDenied},
		"an item without the path": {answer(engine.Object{"Kinds": []engine.Value{engine.Object{"Name": "cat"}}}), engine.ErrPlan},
		"a list that is none":      {answer(engine.Object{"Kinds": "cat"}), engine.ErrPlan},
	} {
		if found, complete, err := got(map[string][]page{"ListKinds": one.pages, "ListCages": nil}); len(found) > 0 || complete || !errors.Is(err, one.want) {
			t.Errorf("%s: Run gave %+v, complete %t and the error %v, want %v", name, found, complete, err, one.want)
		}
	}
}

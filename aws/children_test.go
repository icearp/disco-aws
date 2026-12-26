package aws_test

import (
	"reflect"
	"testing"

	"github.com/icearp/disco-aws/aws"
	"github.com/icearp/disco-aws/internal/engine"
	"github.com/icearp/disco-aws/internal/plan"
)

// TestKept covers "the session keeps the fields of its items that child plans bind" in part 3 of
// "Provider plugin code structure" in the design: each way in which a child takes something of its
// parent, and nothing else.
func TestKept(t *testing.T) {
	t.Parallel()

	const parent = "AWS::Zoo::House"
	list := func(from plan.Binding) *plan.Plan {
		from.From, from.Type = plan.FromParent, parent
		return &plan.Plan{List: plan.List{Call: plan.Call{Inputs: map[string]plan.Binding{"House": from}}}}
	}
	read := &plan.Plan{Reads: []plan.Call{{Inputs: map[string]plan.Binding{"Size": {From: plan.FromParent, Type: parent, Path: "Size"}}}}}
	plans := map[string]*plan.Plan{
		"path": list(plan.Binding{Path: "Place.Number"}), "input": list(plan.Binding{Parameter: "Zoo"}), "read": read,
		"any":   {List: plan.List{Call: plan.Call{Inputs: map[string]plan.Binding{"Of": {From: plan.FromParents, Parents: []plan.Parent{{Type: parent, Path: "Door"}, {Type: "AWS::Zoo::Tent"}}}}}}},
		"named": {ResourceId: plan.ResourceId{Parents: []string{parent}, ParentMember: "Name"}},
	}
	place := engine.Object{"Number": int64(1)}
	got := aws.Kept(plans, parent, engine.Listed{
		Id: "h", Item: engine.Object{"Place": place, "Size": "big", "Name": "north", "Door": "d", "Notes": "long"}, Inputs: engine.Object{"Zoo": "z", "Page": "p"},
	})
	want := engine.Listed{Id: "h", Item: engine.Object{"Place": place, "Size": "big", "Name": "north", "Door": "d"}, Inputs: engine.Object{"Zoo": "z"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the session keeps %+v, want %+v", got, want)
	}
}

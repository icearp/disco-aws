package plan_test

import (
	"maps"
	"slices"
	"testing"

	"github.com/icearp/disco-aws/internal/plan"
)

// TestCalls covers "Children" under part 3 of "Provider plugin code structure" in the design: the
// list call of one kind of parent has an input for the parent, which its stub has to know.
func TestCalls(t *testing.T) {
	t.Parallel()

	own := &plan.List{Operation: "ListOldLocks", Inputs: map[string]plan.Binding{"Size": {From: plan.FromValue}}}
	p := plan.Plan{
		List: plan.List{Operation: "ListLocks", Inputs: map[string]plan.Binding{
			"House": {From: plan.FromParents, Parents: []plan.Parent{{Type: "House"}, {Type: "Barn", Call: own, Input: "Barn"}}},
			"Kind":  {From: plan.FromCall, Call: &plan.List{Operation: "ListKinds"}},
		}},
		Reads: []plan.Call{{Operation: "GetLock", Inputs: map[string]plan.Binding{"Id": {From: plan.FromResourceId}}}},
	}
	want := map[string][]string{"ListLocks": {"House", "Kind"}, "ListOldLocks": {"Barn", "Size"}, "ListKinds": nil, "GetLock": {"Id"}}
	got := map[string][]string{}
	for _, call := range p.Calls() {
		got[call.Operation] = slices.Sorted(maps.Keys(call.Inputs))
	}
	if !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("Calls gave the inputs %q, want %q", got, want)
	}
	if len(own.Inputs) != 1 {
		t.Errorf("Calls changed the plan: the call of the barn has the inputs %v", own.Inputs)
	}
}

package engine_test

import (
	"encoding/json/jsontext"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/engine"
	"github.com/icearp/disco-aws/internal/plan"
)

// values returns the values that a plan gives an input.
func values(texts ...string) []jsontext.Value {
	list := make([]jsontext.Value, 0, len(texts))
	for _, text := range texts {
		list = append(list, jsontext.Value(text))
	}
	return list
}

// TestValuesOfThePlan covers the row "List" of the table of what a plan holds, under "Provider
// plugin code structure" in the design: an input with one value has it in each call, and so has
// the size of a page.
func TestValuesOfThePlan(t *testing.T) {
	t.Parallel()

	p := cages()
	p.List.PageSize = &plan.PageSize{Input: "Max", Size: 1000}
	p.List.Inputs = map[string]plan.Binding{
		"Of":    {From: plan.FromValue, Values: values(`["self"]`)},
		"Scope": {From: plan.FromEachSet, Values: values(`"Local"`, `"AWS"`)},
	}
	s := &service{pages: map[string][]page{"ListCages Max=1000 Of=[self] Scope=Local": answer(listed(leo())), "ListCages Max=1000 Of=[self] Scope=AWS": answer(listed(maya()))}}
	if found, complete, err := scan(t, p, s); len(found) != 2 || !complete || err != nil {
		t.Errorf("Run gave %+v, complete %t and the error %v, want two cages", found, complete, err)
	}
	for name, change := range map[string]func(){
		"no value":              func() { p.List.Inputs["Of"] = plan.Binding{From: plan.FromValue} },
		"fewer than the others": func() { p.List.Inputs["Of"] = plan.Binding{From: plan.FromEachSet, Values: values(`1`)} },
	} {
		change()
		if found, complete, err := scan(t, p, s); len(found) > 0 || complete || !errors.Is(err, engine.ErrPlan) {
			t.Errorf("%s: Run gave %+v, complete %t and the error %v, want engine.ErrPlan", name, found, complete, err)
		}
	}
}

// TestMoreItems covers the same row: an answer that has the items in several lists.
func TestMoreItems(t *testing.T) {
	t.Parallel()

	p := cages()
	p.List.MoreItems = []string{"Dens"}
	for name, one := range map[string]struct {
		out  engine.Object
		want int
		err  error
	}{
		"both lists":           {engine.Object{"Cages": []engine.Value{leo()}, "Dens": []engine.Value{maya()}}, 2, nil},
		"the second list":      {engine.Object{"Dens": []engine.Value{maya()}}, 1, nil},
		"a second that is one": {engine.Object{"Cages": []engine.Value{leo()}, "Dens": "none"}, 0, engine.ErrPlan},
	} {
		found, complete, err := scan(t, p, &service{pages: map[string][]page{"ListCages": answer(one.out)}})
		if len(found) != one.want || complete != (one.err == nil) || !errors.Is(err, one.err) {
			t.Errorf("%s: Run gave %+v, complete %t and the error %v, want %d cages and %v", name, found, complete, err, one.want, one.err)
		}
	}
}

// TestEachValue covers the row "Reads" of the same table: a read that is made once for each value
// that the plan has.
func TestEachValue(t *testing.T) {
	t.Parallel()

	p := cages(read("GetCagePart", map[string]plan.Binding{"Part": {From: plan.FromEachValue, Values: values(`"door"`, `"roof"`)}}))
	s := &service{pages: map[string][]page{
		"ListCages": answer(listed(leo())), "GetCagePart Name=leo Part=door": answer(engine.Object{"Door": "open"}), "GetCagePart Name=leo Part=roof": fails(errDenied),
	}}
	found, complete, err := scan(t, p, s)
	if len(found) != 1 || !complete || err != nil {
		t.Fatalf("Run gave %+v, complete %t and the error %v, want one cage", found, complete, err)
	}
	if got, want := properties(t, found[0])["GetCagePart"], []any{map[string]any{"Door": "open"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("the parts are %v, want %v", got, want)
	}
	if want := []plugin.Unread{{Operation: "GetCagePart", Code: "AccessDenied"}}; !slices.Equal(found[0].Unread, want) {
		t.Errorf("the unread calls are %v, want %v", found[0].Unread, want)
	}
}

// TestReadById covers "Reading by ID what another record names" in the design.
func TestReadById(t *testing.T) {
	t.Parallel()

	p := cages()
	p.List.ById = &plan.ById{Input: "Names", Member: "Name", NamedBy: []string{"AWS::Zoo::Map"}}
	p.List.Inputs = map[string]plan.Binding{"Of": {From: plan.FromValue, Values: values(`"self"`)}}
	p.List.PageSize = &plan.PageSize{Input: "Max", Size: 9}
	for name, one := range map[string]struct {
		maya     []page
		whole    bool
		want     int
		complete bool
		err      error
	}{
		"an item of another":      {answer(listed(maya())), true, 2, true, nil},
		"an item that is gone":    {fails(errGone), true, 1, true, nil},
		"an item that is refused": {fails(errDenied), true, 1, false, plugin.ErrAccessDenied},
		"a broken service":        {fails(errOther), true, 1, false, plugin.ErrUnavailable},
		"not every name is known": {answer(listed(maya())), false, 2, false, nil},
	} {
		s := &service{pages: map[string][]page{"ListCages Max=9 Of=self": answer(listed(leo())), "ListCages Names=[maya]": one.maya}}
		env := engine.Env{
			Unit: plugin.Unit{SubAccountId: account}, Calls: s.call, Classify: classify,
			Named: func(byId *plan.ById) ([]string, bool) {
				if byId.Member != "Name" {
					t.Errorf("%s: Run asked for the names in %q", name, byId.Member)
				}
				return []string{"maya", "leo", "maya"}, one.whole
			},
		}
		found, complete, err := scanEnv(t, p, env)
		if len(found) != one.want || complete != one.complete || !errors.Is(err, one.err) || len(s.asked) != 2 {
			t.Errorf("%s: Run gave %d cages, complete %t and the error %v after the calls %q, want %d, %t and %v after two calls", name, len(found), complete, err, s.asked, one.want, one.complete, one.err)
		}
	}
}

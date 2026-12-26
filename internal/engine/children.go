package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/plan"
)

// ErrNoParent is the error of a listed item whose parent no earlier unit listed.
var ErrNoParent = errors.New("the parent of a resource was not listed")

// Listed is a resource as the plans of its children need it.
type Listed struct {
	// Id is its ResourceId.
	Id string

	// Item is the listed item.
	Item Object

	// Inputs are those of the list call that returned it.
	Inputs Object

	// Read holds the answer of each read, by its operation.
	Read Object
}

// place is one list call: which it is, its inputs, and the parent that it is about, or nil for a
// call about no parent.
type place struct {
	list   *plan.List
	inputs Object
	parent *Listed

	// ofOne says that the call is about one thing that an earlier call listed. That can be gone
	// meanwhile, or not be the identity's to read, and says nothing about the others.
	ofOne bool
}

// places returns the list calls that the plan makes, for each parent in turn.
func (r *runner) places(ctx context.Context) ([]place, error) {
	sets, err := listInputs(&r.plan.List)
	if err != nil {
		return nil, err
	}
	var places []place
	for _, under := range r.parentPlaces() {
		for _, inputs := range sets {
			at := under
			at.inputs = maps.Clone(inputs)
			maps.Copy(at.inputs, under.inputs)
			if err = r.fill(at); err != nil {
				return nil, err
			}
			places = append(places, at)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.plan.List.Inputs)) {
		if binding := r.plan.List.Inputs[name]; binding.From == plan.FromCall {
			if places, err = r.forEachOf(ctx, places, name, binding); err != nil {
				return nil, err
			}
		}
	}
	return places, nil
}

// parentPlaces returns a place for each parent, with the inputs that only a parent of its type
// gives. Without any kind of parent it returns the one place of the plan's list call.
func (r *runner) parentPlaces() []place {
	list := &r.plan.List
	for name, binding := range list.Inputs {
		switch binding.From { //nolint:exhaustive // the other sources are about no parent
		case plan.FromParent:
			return r.under(list, plan.Parent{Type: binding.Type}, "")
		case plan.FromParents:
			var places []place
			for _, parent := range binding.Parents {
				if parent.Call != nil {
					places = append(places, r.under(parent.Call, parent, parent.Input)...)
				} else {
					places = append(places, r.under(list, parent, name)...)
				}
			}
			return places
		}
	}
	return []place{{list: list}}
}

// under returns a place for each parent of one type. The input of the name takes the parent's
// ResourceId, or the member of it that the parent's Path says. It can be empty for none.
func (r *runner) under(list *plan.List, kind plan.Parent, input string) []place {
	var places []place
	for _, parent := range r.parents(kind.Type) {
		at := place{list: list, inputs: Object{}, parent: &parent, ofOne: true}
		if input != "" {
			at.inputs[input] = parent.Id
		}
		if input != "" && kind.Path != "" {
			at.inputs[input] = parent.Item[kind.Path]
		}
		places = append(places, at)
	}
	return places
}

// namedPlaces returns a place for each item that another resource names and the list calls did
// not return. AWS refuses a whole call for one ID that it does not find, so each has its own.
func (r *runner) namedPlaces() []place {
	byId := r.plan.List.ById
	if byId == nil {
		return nil
	}
	ids, complete := r.env.Named(byId)
	r.part = r.part || !complete
	var places []place
	for _, id := range slices.Compact(slices.Sorted(slices.Values(ids))) {
		if !r.ids[id] {
			places = append(places, place{list: &r.plan.List, inputs: Object{byId.Input: []Value{id}}, ofOne: true})
		}
	}
	return places
}

// forEachOf returns each place once for each item that another list call returns, with the
// value that an input takes from the item.
func (r *runner) forEachOf(ctx context.Context, places []place, name string, binding plan.Binding) ([]place, error) {
	var longer []place
	for page, err := range r.pages(ctx, &binding.Call.Call, Object{}) {
		if err != nil {
			_, err = r.env.Classify(binding.Call.Operation, err)
			return nil, fmt.Errorf("list with %s: %w", binding.Call.Operation, err)
		}
		values, err := membersAt(page, strings.Join(binding.Call.Items, "."), binding.Path)
		if err != nil {
			return nil, fmt.Errorf("list with %s: %w", binding.Call.Operation, err)
		}
		for _, value := range values {
			for _, at := range places {
				at.inputs, at.ofOne = maps.Clone(at.inputs), true
				at.inputs[name] = value
				longer = append(longer, at)
			}
		}
	}
	return longer, nil
}

// fromCall returns the value that the list call took from an item of another list call.
func (r *reading) fromCall(binding plan.Binding) (value Value, has bool) {
	value, has = r.place.inputs[inputLike(r.plan, binding)]
	return value, has
}

// inputLike returns the name of the input of the list call that takes the same value of the same
// other call as a binding, or empty text.
func inputLike(p *plan.Plan, binding plan.Binding) string {
	for name, one := range p.List.Inputs {
		if one.From == plan.FromCall && binding.Call != nil && one.Path == binding.Path && one.Call.Operation == binding.Call.Operation {
			return name
		}
	}
	return ""
}

// fill sets the inputs that take a value from the one parent or from the scan unit. A list call
// of another kind of parent has inputs of its own.
func (r *runner) fill(at place) error {
	for name, binding := range at.list.Inputs {
		var value Value
		var has bool
		switch binding.From { //nolint:exhaustive // the inputs of the other sources are set elsewhere, and Check knows them
		case plan.FromParent:
			value, has = at.fromParent(binding)
		case plan.FromScanUnit:
			value, has = r.fromUnit(binding)
		default:
			continue
		}
		if !has {
			return fmt.Errorf("%w: the %s %s has no %s%s for the input %s", ErrPlan, binding.From, binding.Type, binding.Path, binding.Parameter, name)
		}
		at.inputs[name] = value
	}
	return nil
}

// fromUnit returns the value that a binding takes from the scan unit. A global unit has no
// Region.
func (r *runner) fromUnit(binding plan.Binding) (value Value, has bool) {
	text := map[string]string{"Account": r.env.Unit.SubAccountId, "Region": r.env.Unit.RegionId}[binding.Path]
	return text, text != ""
}

// fromParent returns the value that a binding takes from the parent.
func (p place) fromParent(binding plan.Binding) (value Value, has bool) {
	switch {
	case p.parent == nil:
		return nil, false
	case binding.Path == "":
		value, has = p.parent.Inputs[binding.Parameter]
		return value, has
	default:
		return valueAt(p.parent.Item, binding.Path)
	}
}

// parents returns the resources of a type that the earlier units listed. The unit does not claim
// to be whole where they are not all.
func (r *runner) parents(resourceType string) []Listed {
	listed, complete := r.env.Parents(resourceType)
	r.part = r.part || !complete
	return listed
}

// derivedId returns the ID that disco gives a resource without one of its own, and that of its
// parent.
func (r *runner) derivedId(at place, item Object) (id, parentId string, err error) {
	var key []plugin.KeyField
	rule := r.plan.ResourceId
	switch {
	case at.parent != nil:
		parentId = at.parent.Id
	case rule.ParentMember != "":
		parentId, err = r.parentNamed(item)
	default:
		parentId = "arn:" + r.env.Unit.PartitionId + ":iam::" + r.env.Unit.SubAccountId + ":root"
		if r.env.Unit.RegionId != "" {
			key = append(key, plugin.KeyField{Name: "Region", Value: r.env.Unit.RegionId})
		}
	}
	if err != nil {
		return "", "", err
	}
	fields, err := keyOf(rule, item)
	if err != nil {
		return "", "", err
	}
	id, err = plugin.DerivedId(r.plan.Type, append(key, fields...), parentId)
	if err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrPlan, err)
	}
	return id, parentId, nil
}

// parentNamed returns the ResourceId of the parent that an item names by a member.
func (r *runner) parentNamed(item Object) (string, error) {
	member := r.plan.ResourceId.ParentMember
	name, err := textAt(item, member)
	if err != nil {
		return "", err
	}
	id, has := r.named[name]
	if !has {
		return "", fmt.Errorf("%w: its %s is that of none", ErrNoParent, member)
	}
	return id, nil
}

// nameParents notes the name of each parent, for a plan whose items name their parent. It asks
// for the parents before anything is listed, so that the unit knows whether they are all there
// are also where it lists nothing.
func (r *runner) nameParents() {
	member := r.plan.ResourceId.ParentMember
	if member == "" {
		return
	}
	r.named = map[string]string{}
	for _, parentType := range r.plan.ResourceId.Parents {
		for _, parent := range r.parents(parentType) {
			if name, isText := parent.Item[member].(string); isText && name != "" {
				r.named[name] = parent.Id
			}
		}
	}
}

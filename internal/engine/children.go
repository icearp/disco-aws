package engine

import (
	"errors"
	"fmt"
	"maps"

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
}

// place is what one list call is asked: its inputs, and the parent that they are about, or nil
// for a call about no parent.
type place struct {
	inputs Object
	parent *Listed
}

// places returns what the list calls of the plan are asked, for each parent in turn.
func (r *runner) places() ([]place, error) {
	sets, err := listInputs(r.plan.List.Inputs)
	if err != nil {
		return nil, err
	}
	parents := []*Listed{nil}
	if parentType := parentType(r.plan.List.Inputs); parentType != "" {
		parents = nil
		for _, parent := range r.parents(parentType) {
			parents = append(parents, &parent)
		}
	}
	var places []place
	for _, parent := range parents {
		for _, inputs := range sets {
			at := place{inputs: maps.Clone(inputs), parent: parent}
			if err := r.fill(at); err != nil {
				return nil, err
			}
			places = append(places, at)
		}
	}
	return places, nil
}

// fill sets the inputs that take a value from the parent or from the scan unit.
func (r *runner) fill(at place) error {
	for name, binding := range r.plan.List.Inputs {
		var value Value
		var has bool
		switch binding.From { //nolint:exhaustive // Check lets no other source through but EachSet, whose values are set.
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

// parentType returns the type that the inputs of a call take a value from, or empty text.
func parentType(bindings map[string]plan.Binding) string {
	for _, binding := range bindings {
		if binding.From == plan.FromParent {
			return binding.Type
		}
	}
	return ""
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

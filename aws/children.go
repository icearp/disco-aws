package aws

import (
	"slices"
	"strings"
	"sync"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/engine"
	"github.com/icearp/disco-aws/internal/plan"
)

// family keeps what the scan units list of the types that have children, until the session
// ends.
type family struct {
	// needs are the members of an item, and the inputs of its list call, that the plans of
	// its children take, by the parent's type.
	needs map[string]need

	mutex  sync.Mutex
	listed map[scope]listing
}

// need is what the children of a type take of it, and the names of the members that hold the
// ID of an item which another plan reads by it.
type need struct{ members, inputs, ids []string }

// scope is what a scan unit covers. The account is that of the session.
type scope struct{ resourceType, regionId string }

// listing is what a scan unit listed, and the IDs that it names, by the member that holds them.
// whole says that it is all there is.
type listing struct {
	resources []engine.Listed
	named     map[string][]string
	whole     bool
}

// newFamily returns the family of some plans, with nothing listed.
func newFamily(plans map[string]*plan.Plan) *family {
	f := &family{needs: map[string]need{}, listed: map[scope]listing{}}
	for _, one := range plans {
		for _, parent := range one.ResourceId.Parents {
			f.add(parent, one.ResourceId.ParentMember, "")
		}
		for _, call := range one.Calls() {
			for _, binding := range call.Inputs {
				f.addOf(binding)
			}
		}
		if byId := one.List.ById; byId != nil {
			for _, naming := range byId.NamedBy {
				known := f.needs[naming]
				known.ids = append(known.ids, byId.Member)
				f.needs[naming] = known
			}
		}
	}
	return f
}

// addOf notes what a binding takes of a parent, if it does.
func (f *family) addOf(binding plan.Binding) {
	if binding.From == plan.FromParent {
		f.add(binding.Type, binding.Path, binding.Parameter)
	}
	for _, parent := range binding.Parents {
		f.add(parent.Type, parent.Path, "")
	}
}

// add notes that a child takes the member at a path of its parent, and an input of the
// parent's list call. Each can be empty.
func (f *family) add(parent, path, input string) {
	known := f.needs[parent]
	member, _, _ := strings.Cut(path, ".")
	known.members, known.inputs = append(known.members, member), append(known.inputs, input)
	f.needs[parent] = known
}

// parents returns what the units in the scope of a unit listed of a type.
func (f *family) parents(unit plugin.Unit, resourceType string) ([]engine.Listed, bool) {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	found := f.listed[scope{resourceType, unit.RegionId}]
	return found.resources, found.whole
}

// named returns the IDs that the units in the scope of a unit saw for a plan that reads by ID.
func (f *family) named(unit plugin.Unit, byId *plan.ById) (ids []string, whole bool) {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	whole = true
	for _, resourceType := range byId.NamedBy {
		found := f.listed[scope{resourceType, unit.RegionId}]
		ids, whole = append(ids, found.named[byId.Member]...), whole && found.whole
	}
	return ids, whole
}

// put keeps what a unit listed, in place of what an earlier run of it did.
func (f *family) put(unit plugin.Unit, resourceType string, found listing) {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	f.listed[scope{resourceType, unit.RegionId}] = found
}

// take adds a listed resource to a listing.
func (n need) take(found *listing, one engine.Listed) {
	if len(n.members) > 0 {
		found.resources = append(found.resources, n.part(one))
	}
	for _, member := range n.ids {
		if found.named == nil {
			found.named = map[string][]string{}
		}
		found.named[member] = appendTexts(appendTexts(found.named[member], one.Item, member), one.Read, member)
	}
}

// appendTexts appends the text of each member of a name, at any depth of a value. AWS gives
// empty text for some IDs that are not there.
func appendTexts(to []string, value engine.Value, member string) []string {
	switch given := value.(type) {
	case engine.Object:
		for name, inner := range given {
			if text, isText := inner.(string); isText && text != "" && name == member {
				to = append(to, text)
			}
			to = appendTexts(to, inner, member)
		}
	case []engine.Value:
		for _, inner := range given {
			to = appendTexts(to, inner, member)
		}
	}
	return to
}

// part returns a listed resource with nothing but what its children take, so that a scan does
// not hold every resource in memory.
func (n need) part(one engine.Listed) engine.Listed {
	return engine.Listed{Id: one.Id, Item: only(one.Item, n.members), Inputs: only(one.Inputs, n.inputs)}
}

// only returns some members of an object.
func only(object engine.Object, names []string) engine.Object {
	part := engine.Object{}
	for name, value := range object {
		if slices.Contains(names, name) {
			part[name] = value
		}
	}
	return part
}

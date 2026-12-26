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

// need is what the children of a type take of it.
type need struct{ members, inputs []string }

// scope is what a scan unit covers. The account is that of the session.
type scope struct{ resourceType, regionId string }

// listing is what a scan unit listed. whole says that it is all there is.
type listing struct {
	resources []engine.Listed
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

// put keeps what a unit listed, in place of what an earlier run of it did.
func (f *family) put(unit plugin.Unit, resourceType string, found listing) {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	f.listed[scope{resourceType, unit.RegionId}] = found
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

package planner

import (
	"slices"
	"strings"

	"github.com/icearp/disco-aws/gen/published"
	"github.com/icearp/disco-aws/gen/smithy"
	"github.com/icearp/disco-aws/internal/plan"
)

// account stands for the parent of a type that belongs to no resource but the account.
const account = "account"

// draft is a plan that is being made, with what the rules need to know beside it.
type draft struct {
	plan.Plan

	// prefix is the IAM prefix of the type's namespace: ec2 for AWS::EC2::Instance.
	prefix string
	schema published.Schema

	// lister is the operation that lists the type, or nil while none is chosen. item is the
	// shape of one listed item.
	lister *smithy.Operation
	item   *smithy.Shape

	// parent is the type that the resources are identified under, or account, or empty. A
	// type that can be under any of several has them in ResourceId.Parents instead, and
	// severalParents set.
	parent         string
	severalParents bool

	// partOf is the type that this one is a part of, or that records the same resource.
	// partReason says why, and partCalls are the operations that its data comes from.
	partOf, partReason string
	partCalls          []string
	sameResource       bool

	// gap says why a type that is known is not recorded.
	gap string

	// noArn says that nothing of an item is, or gives, an ARN.
	noArn bool

	// keyCheck names the delete call that the key was compared with, or says why none was.
	keyCheck string

	// misses are the places where no rule decided. setAside and denied are the calls that a
	// handler names and the plan does not make, each with its reason.
	misses, setAside, denied []string

	// unreadable are the inputs of reads whose pattern Go cannot read.
	unreadable []string
}

// started reports whether the plan's list call is filled, but perhaps for its inputs.
func (d *draft) started() bool {
	return d.List.Operation != ""
}

// listed reports whether a type is listed by a call of its own and is no part.
func (d *draft) listed() bool {
	return d.started() && d.partOf == ""
}

// identified reports whether a rule for the ResourceId was found.
func (d *draft) identified() bool {
	return d.ResourceId.Rule != ""
}

// miss notes a place where no rule decided.
func (d *draft) miss(text string) {
	d.misses = append(d.misses, text)
}

// leaveOut notes a call that the plan does not make.
func (d *draft) leaveOut(action, reason string) {
	d.setAside = append(d.setAside, action+": "+reason)
}

// parents returns the types that the resources are identified under.
func (d *draft) parents() []string {
	if d.severalParents {
		return d.ResourceId.Parents
	}
	if d.parent == "" || d.parent == account {
		return nil
	}
	return []string{d.parent}
}

// listedUnder returns the types that the resources are identified under, or that an input
// takes a value of.
func (d *draft) listedUnder() []string {
	parents := slices.Clone(d.ResourceId.Parents)
	d.bindings(func(binding *plan.Binding) {
		if binding.From == plan.FromParent {
			parents = append(parents, binding.Type)
		}
		for _, parent := range binding.Parents {
			parents = append(parents, parent.Type)
		}
	})
	return parents
}

// waitsFor returns the types that the core has to list before this one.
func (d *draft) waitsFor() []string {
	if d.List.ById == nil {
		return d.listedUnder()
	}
	return append(d.listedUnder(), d.List.ById.NamedBy...)
}

// calls returns every call of the plan: the list call, the calls that its inputs take values
// from, and the reads.
func (d *draft) calls() []plan.Call {
	calls := []plan.Call{d.List.Call}
	for _, name := range sortedKeys(d.List.Inputs) {
		binding := d.List.Inputs[name]
		if binding.Call != nil {
			calls = append(calls, binding.Call.Call)
		}
		for _, parent := range binding.Parents {
			if parent.Call != nil {
				calls = append(calls, parent.Call.Call)
			}
		}
	}
	return append(calls, d.Reads...)
}

// bindings calls a function for each binding of the plan's calls, which may change it.
func (d *draft) bindings(change func(*plan.Binding)) {
	inputs := []map[string]plan.Binding{d.List.Inputs}
	for _, read := range d.Reads {
		inputs = append(inputs, read.Inputs)
	}
	for _, of := range inputs {
		for name, binding := range of {
			change(&binding)
			of[name] = binding
		}
	}
}

// join returns the path of a member below a path.
func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// lastName returns the name of the member that a path ends in.
func lastName(path string) string {
	return path[strings.LastIndex(path, ".")+1:]
}

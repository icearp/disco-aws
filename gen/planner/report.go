package planner

import (
	"slices"

	"github.com/icearp/disco-aws/internal/plan"
)

// Report is the summary of a run, for the reader of a change to the plans. What a reader must
// not miss comes first: an action that users have to grant, a path that a stored fingerprint
// is made from, and the rule for a ResourceId, whose change would make every stored resource
// of the type look deleted and created again.
type Report struct {
	// Actions are the IAM actions that the plans need.
	Actions []string `json:"Actions"`

	// Paths holds the volatile and the secret paths of each type that has any.
	Paths map[string]Paths `json:"Paths"`

	// ResourceIds holds the rule for the ResourceId of each planned type.
	ResourceIds map[string]plan.ResourceId `json:"ResourceIds"` //nolint:revive // the plural of the column ResourceId

	// KeyChecks says, for each type whose key no hint gives, which delete call the key was
	// compared with.
	KeyChecks map[string]string `json:"KeyChecks"`

	// Gaps are the types that are known and not planned, each with the reason.
	Gaps map[string]string `json:"Gaps"`

	// Parts are the types that another type's plan covers.
	Parts map[string]Part `json:"Parts"`

	// Hints are the hints in use, each as its kind and target.
	Hints []string `json:"Hints"`

	// Denied holds, for each type, the actions that a deny-list keeps out of its plan.
	// DeniedIdle are the entries of the deny-lists that no plan would have called.
	Denied     map[string][]string `json:"Denied"`
	DeniedIdle []string            `json:"DeniedIdle"`

	// Idle are the types that can be read by ID, and that no planned type can name.
	Idle []string `json:"Idle"`

	// IdsLeftOut are the names of members that can hold an ID and that are no reference in at
	// least one place. A name that ends in Id, or in Ids for a list, names no planned type there
	// that the core can find by its unique ID. A name such as Subnets or SubnetIdentifier names
	// a planned type, and does not say whether its text is an ID.
	IdsLeftOut []string `json:"IdsLeftOut"` //nolint:revive // the plural of Id, as the API models write it

	// SetAside holds, for each type, the calls that a CloudFormation handler names and the
	// plan does not make, each with the reason.
	SetAside map[string][]string `json:"SetAside"`

	// Unreadable holds, for each type, the inputs whose pattern Go cannot read. The engine
	// makes such a call for any value.
	Unreadable map[string][]string `json:"Unreadable"`
}

// Paths are the paths of a type that a stored fingerprint is made from.
type Paths struct {
	Volatile []string `json:"Volatile,omitempty"`

	Ordered []string `json:"Ordered,omitempty"`

	// Secret holds the secret paths by the operation whose answer they are in.
	Secret map[string][]string `json:"Secret,omitempty"`
}

// Part is a type that another type's plan covers.
type Part struct {
	// Of is that other type.
	Of string `json:"Of"`

	// SameResource says that both types are one AWS resource.
	SameResource bool `json:"SameResource,omitzero"`

	// Why says why it is a part, where the names alone do not.
	Why string `json:"Why,omitempty"`

	// Calls are the operations that return it, which other plans make already.
	Calls []string `json:"Calls,omitempty"`
}

// report returns the summary of the drafts.
func (g *generator) report(in Inputs) Report {
	r := Report{
		Paths: map[string]Paths{}, ResourceIds: map[string]plan.ResourceId{}, KeyChecks: map[string]string{},
		Gaps: map[string]string{}, Parts: map[string]Part{}, Denied: map[string][]string{},
		SetAside: map[string][]string{}, Unreadable: map[string][]string{},
	}
	actions, hit := map[string]bool{}, map[string]bool{}
	for d := range g.ordered() {
		r.add(d)
		for _, action := range d.actions() {
			actions[action] = true
		}
		for _, action := range d.denied {
			hit[action] = true
		}
	}
	for _, name := range g.noHandler {
		r.Gaps[name] = "its CloudFormation schema has no handler that lists or reads it"
	}
	r.Actions, r.IdsLeftOut = sortedKeys(actions), g.idsLeftOut
	for _, hint := range in.Hints {
		r.Hints = append(r.Hints, string(hint.Kind)+" "+hint.Target)
	}
	for action := range g.denied {
		if !hit[action] {
			r.DeniedIdle = append(r.DeniedIdle, action)
		}
	}
	slices.Sort(r.DeniedIdle)
	return r
}

// add puts what is known about one type into the report.
func (r *Report) add(d *draft) {
	addNotes(r.Denied, d.Type, d.denied)
	addNotes(r.SetAside, d.Type, d.setAside)
	addNotes(r.Unreadable, d.Type, d.unreadable)
	switch {
	case d.gap != "":
		r.Gaps[d.Type] = d.gap
		return
	case d.partOf != "":
		r.Parts[d.Type] = Part{Of: d.partOf, SameResource: d.sameResource, Why: d.partReason, Calls: d.partCalls}
		return
	}
	r.ResourceIds[d.Type] = d.ResourceId
	if d.keyCheck != "" {
		r.KeyChecks[d.Type] = d.keyCheck
	}
	if d.List.ById != nil && len(d.List.ById.NamedBy) == 0 {
		r.Idle = append(r.Idle, d.Type)
	}
	secret := map[string][]string{}
	for _, call := range d.Calls() {
		if len(call.Secret) > 0 {
			secret[call.Operation] = call.Secret
		}
	}
	if len(d.Volatile) > 0 || len(d.Ordered) > 0 || len(secret) > 0 {
		r.Paths[d.Type] = Paths{Volatile: d.Volatile, Ordered: d.Ordered, Secret: secret}
	}
}

// addNotes adds a type's notes in order, each once. A handler is looked at by several rules,
// so its notes repeat.
func addNotes(to map[string][]string, typeName string, notes []string) {
	if len(notes) > 0 {
		to[typeName] = slices.Compact(slices.Sorted(slices.Values(notes)))
	}
}

// actions returns the IAM actions that a recorded plan needs.
func (d *draft) actions() []string {
	if d.gap != "" || !d.listed() {
		return nil
	}
	actions := slices.Clone(d.MoreActions)
	for _, call := range d.Calls() {
		actions = append(actions, call.Action)
	}
	return actions
}

// Package plan is the format of a plan: everything that is known about one AWS resource
// type, as data. The generator writes plans, and the engine runs them.
//
// A path in a plan names a part of an API answer, as "Role.Tags" or "Rules[*].Id". Its
// members have the names of the API model. "[*]" is every element of a list, and "*" is
// every value of a map.
package plan

import (
	"encoding/json/jsontext"
	"maps"
	"slices"
	"strings"
)

// Plan is how one resource type is listed, read and identified.
type Plan struct {
	// Type is the CloudFormation name of the type, as AWS::EC2::Instance.
	Type string `json:"Type"`

	// Merges names the CloudFormation types that this one stands for, where several name
	// the same AWS resource. It is empty for any other type.
	Merges []string `json:"Merges,omitempty"`

	// List lists the resources of the type.
	List List `json:"List"`

	// Reads are the calls that read one resource.
	Reads []Call `json:"Reads,omitempty"`

	// ResourceId says how a resource's ResourceId is built.
	ResourceId ResourceId `json:"ResourceId"`

	// Tags is the path of the resource's own tags, or empty where the API gives none. A
	// path here, as in the fields below, starts at a member of the listed item, or at the
	// name of one of the Reads.
	Tags string `json:"Tags,omitempty"`

	// Name says where the resource's name comes from.
	Name Name `json:"Name,omitzero"`

	// Zones are the paths that can name the resource's availability zone.
	Zones []string `json:"Zones,omitempty"`

	// UniqueId is the path of the ID that AWS never gives to a second resource, or empty.
	UniqueId string `json:"UniqueId,omitempty"`

	// CreatedTime is the path of the time the resource was created, or empty. It is empty
	// too where that time can change while the resource stays the same.
	CreatedTime string `json:"CreatedTime,omitempty"`

	// Volatile are the paths that change while the resource stays the same.
	Volatile []string `json:"Volatile,omitempty"`

	// Ordered are the lists whose order is content.
	Ordered []string `json:"Ordered,omitempty"`

	// References are the paths whose value is the unique ID of another resource, as vpc-1. The
	// record has an edge for each, beside one for each ARN.
	References []string `json:"References,omitempty"`

	// Placeholders are the values at the reference paths that lead to no one resource, as local
	// for the gateway of a route.
	Placeholders []string `json:"Placeholders,omitempty"`

	// Owner is the path of the account that owns the resource, or empty.
	Owner string `json:"Owner,omitempty"`

	// OwnerInArn says that the account part of the ResourceId names the owner.
	OwnerInArn bool `json:"OwnerInArn,omitzero"`

	// Global says that the type is listed once in an account, and not once in a Region.
	Global bool `json:"Global,omitzero"`

	// CallRegion is the one Region whose endpoint answers for a global type, or empty for
	// the endpoint that the SDK picks.
	CallRegion string `json:"CallRegion,omitempty"`

	// MoreActions are the IAM actions that the calls need beside their own.
	MoreActions []string `json:"MoreActions,omitempty"`
}

// Calls returns every call that the plan can make, each with all inputs that it is given: the
// list call, those that its inputs need, and the reads.
func (p *Plan) Calls() []Call {
	list := p.List.Call
	if p.List.ById != nil {
		list = list.with(p.List.ById.Input, Binding{From: FromValue})
	}
	if p.List.PageSize != nil {
		list = list.with(p.List.PageSize.Input, Binding{From: FromValue})
	}
	calls := []Call{list}
	for _, name := range slices.Sorted(maps.Keys(p.List.Inputs)) {
		binding := p.List.Inputs[name]
		if binding.Call != nil {
			calls = append(calls, binding.Call.Call)
		}
		for _, parent := range binding.Parents {
			if parent.Call != nil {
				calls = append(calls, parent.Call.with(parent.Input, Binding{From: FromParents, Parents: []Parent{parent}}))
			}
		}
	}
	return append(calls, p.Reads...)
}

// InRecord returns paths of the plan as paths in a record. Where a path starts with the name of a
// read, the record has each answer of a read that repeats.
func (p *Plan) InRecord(paths []string) []string {
	answers := map[string]string{}
	for _, read := range p.Reads {
		answers[read.Operation] = read.Member()
	}
	changed := make([]string, 0, len(paths))
	for _, path := range paths {
		first, rest, _ := strings.Cut(path, ".")
		if answer, has := answers[first]; has {
			path = answer + "." + rest
		}
		changed = append(changed, path)
	}
	return changed
}

// with returns a copy of the call with one more input.
func (c Call) with(name string, binding Binding) Call {
	inputs := map[string]Binding{name: binding}
	maps.Copy(inputs, c.Inputs)
	c.Inputs = inputs
	return c
}

// Call is one API operation, and where its inputs come from.
type Call struct {
	// Service is the API service: the name of its package in AWS's SDK for Go.
	Service string `json:"Service"`

	// Operation is the operation's name in the API model.
	Operation string `json:"Operation"`

	// Action is the IAM action that allows the call.
	Action string `json:"Action"`

	// Inputs say where the value of each input comes from.
	Inputs map[string]Binding `json:"Inputs,omitempty"`

	// Secret are the paths, in the operation's whole answer, whose value the API model
	// marks sensitive.
	Secret []string `json:"Secret,omitempty"`

	// AskedOnlyWith is a member of the listed item without which a read is not asked, or empty.
	AskedOnlyWith string `json:"AskedOnlyWith,omitempty"`

	// NotSaved are the paths in the operation's whole answer that are never stored.
	NotSaved []string `json:"NotSaved,omitempty"`

	// Documents are the paths, in the operation's whole answer, of text that can hold a JSON
	// document. Where it holds an object, the object is stored in place of the text.
	Documents []string `json:"Documents,omitempty"`
}

// Member returns the path of the answer in a record: the name of the operation, and each
// element of the list for a read that repeats.
func (c *Call) Member() string {
	if c.Repeats() {
		return c.Operation + "[*]"
	}
	return c.Operation
}

// Repeats reports whether a read makes one call for each of several values. The answers of
// such a read are stored as a list.
func (c *Call) Repeats() bool {
	for _, binding := range c.Inputs {
		if binding.From == FromRead || binding.From == FromEachValue {
			return true
		}
	}
	return false
}

// List is the call that lists a type.
type List struct {
	Call

	// Items leads to the listed items: a member of the answer that is a list, then a member
	// of each of its elements, and so on. It is empty where the whole answer is one item.
	Items []string `json:"Items,omitempty"`

	// MoreItems are further members of the answer that list items of the same shape.
	MoreItems []string `json:"MoreItems,omitempty"`

	// OnlyWith is a member that an item must have to be one of the type, or empty.
	OnlyWith string `json:"OnlyWith,omitempty"`

	// EmptyWhen is the code of the error with which AWS says that there is nothing to list, or
	// empty.
	EmptyWhen string `json:"EmptyWhen,omitempty"`

	// ParentWhere tells an item that is the parent itself, by the value of its members. Such
	// an item is left out. It is empty where no item is one.
	ParentWhere map[string]string `json:"ParentWhere,omitempty"`

	// ById reads an item that the list call leaves out and another resource names.
	ById *ById `json:"ById,omitempty"`

	// PageSize asks for pages of a size, where the API model has a limit for it.
	PageSize *PageSize `json:"PageSize,omitempty"`
}

// PageSize is an input of a list call and the number of items that it asks for.
type PageSize struct {
	Input string `json:"Input"`
	Size  int64  `json:"Size"`
}

// Narrowed reports whether the call asks for some items alone, by values that the plan has. An
// item of another owner that such a call returns is one that the account uses.
func (l *List) Narrowed() bool {
	for _, binding := range l.Inputs {
		if binding.From == FromValue || binding.From == FromEachSet {
			return true
		}
	}
	return false
}

// ById is how to read items by their ID with the operation that lists the type.
type ById struct {
	// Input is the input that takes the IDs.
	Input string `json:"Input"`

	// Member is the member that holds the ID, in an item and in what names one.
	Member string `json:"Member"`

	// NamedBy are the types whose resources can name an item.
	NamedBy []string `json:"NamedBy,omitempty"`
}

// Source is the kind of place that the value of an input comes from.
type Source string

const (
	// FromItem is the member Path of the listed item, or the whole item for no Path.
	FromItem Source = "Item"

	// FromParent is the member Path of an item of the type Type. For no Path it is the value
	// that the input Parameter had when that item was listed.
	FromParent Source = "Parent"

	// FromParents is a value of an item of any of several types, as Parents say.
	FromParents Source = "Parents"

	// FromResourceId is the resource's own ResourceId.
	FromResourceId Source = "ResourceId"

	// FromScanUnit is the Partition, the Region or the Account of the scan unit, as Path
	// says.
	FromScanUnit Source = "ScanUnit"

	// FromRead is a value in the answer of an earlier read, Operation: each element of its
	// list Items, or the member Path of each element.
	FromRead Source = "Read"

	// FromValue is the one value of Values.
	FromValue Source = "Value"

	// FromEachValue makes the call once for each of Values.
	FromEachValue Source = "EachValue"

	// FromEachSet makes the call once for each place in Values, which all inputs of this
	// kind share. A null leaves the input out of that call.
	FromEachSet Source = "EachSet"

	// FromCall is the member Path of each item that Call lists.
	FromCall Source = "Call"
)

// Binding says where the value of one input comes from. From decides which of the other
// fields it has.
type Binding struct {
	From      Source           `json:"From"`
	Type      string           `json:"Type,omitempty"`
	Path      string           `json:"Path,omitempty"`
	Parameter string           `json:"Parameter,omitempty"`
	Operation string           `json:"Operation,omitempty"`
	Items     string           `json:"Items,omitempty"`
	Values    []jsontext.Value `json:"Values,omitempty"`
	Parents   []Parent         `json:"Parents,omitempty"`
	Call      *List            `json:"Call,omitempty"`

	// Pattern is the regular expression that the API model gives for the input. The call is
	// not made for a value that does not match it as a whole.
	Pattern string `json:"Pattern,omitempty"`
}

// Parent is one of several types that a resource can be listed under.
type Parent struct {
	// Type is the parent's type.
	Type string `json:"Type"`

	// Path is the member of the parent's item that the input takes. For no Path the input
	// takes the parent's ResourceId.
	Path string `json:"Path,omitempty"`

	// Call lists the resources under a parent of this type, where that is not the plan's own
	// list call. Input is the input of Call that takes the value.
	Call  *List  `json:"Call,omitempty"`
	Input string `json:"Input,omitempty"`
}

// Rule is how a ResourceId is built.
type Rule string

const (
	// Member is the member Path of the listed item.
	Member Rule = "Member"

	// Format is an ARN format, whose parts Parts binds to members of the listed item.
	Format Rule = "Format"

	// Derived is the ID that disco builds from the parent's ResourceId and the Key.
	Derived Rule = "Derived"
)

// ResourceId is how the ResourceId of a resource is built. Rule decides which of the other
// fields it has.
type ResourceId struct {
	Rule   Rule              `json:"Rule"`
	Path   string            `json:"Path,omitempty"`
	Format string            `json:"Format,omitempty"`
	Parts  map[string]string `json:"Parts,omitempty"`

	// Parents are the types that a derived ID can be under. For none of them it is under the
	// account.
	Parents []string `json:"Parents,omitempty"`

	// ParentMember is the member that holds the parent's ID, in the item and in the parent's
	// item, where no input of the list call names the parent.
	ParentMember string `json:"ParentMember,omitempty"`

	// Key are the members of the item that tell the resources under one parent apart. It is
	// empty where a parent has one resource of the type.
	Key []string `json:"Key,omitempty"`

	// MayBeAbsent are those of Key that an item need not have.
	MayBeAbsent []string `json:"MayBeAbsent,omitempty"`
}

// Name is where the name of a resource comes from. The zero value is a type with none.
type Name struct {
	// Path is the member of the listed item that holds the name.
	Path string `json:"Path,omitempty"`

	// Tag is the key of the tag whose value is the name, where Path is empty.
	Tag string `json:"Tag,omitempty"`
}

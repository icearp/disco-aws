// Package hints reads the hints and the two deny-lists. A hint is one fact about AWS that no
// general rule of the generator and no file that AWS publishes gives. A deny-list names
// operations that the plugin never calls.
package hints

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrBadHints is the error of a file of hints, or of a deny-list, that cannot be used.
var ErrBadHints = errors.New("the hints cannot be used")

// Kind is a kind of hint. The kinds are a closed set.
type Kind string

const (
	// FieldFor gives another name of a member. Its target is a type or an IAM prefix, and the
	// member: "AWS::Lambda::Alias:Qualifier" or "s3:Bucket". Its value is text.
	FieldFor Kind = "field_for"

	// ItemsPath gives the path to a type's items in the answer of its list call. Its target is
	// a type, and its value a list of members.
	ItemsPath Kind = "items_path"

	// BelongsTo gives the type that a type is a part of. Both are types.
	BelongsTo Kind = "belongs_to"

	// SameResourceAs gives the type that records the same resource as a type through another
	// call. Both are types.
	SameResourceAs Kind = "same_resource_as"

	// IamResource gives the name that the IAM Service Reference has for a type.
	IamResource Kind = "iam_resource"

	// ResourceIdField gives the member of a type's item that holds its ARN.
	ResourceIdField Kind = "resource_id_field"

	// ChildKey gives the members that tell the resources of a type under one parent apart.
	ChildKey Kind = "child_key"

	// ParentField gives the member that holds the parent's ID, in the item and in the
	// parent's item.
	ParentField Kind = "parent_field"

	// ListInputValue gives fixed values for inputs of a type's list call: an object of
	// inputs, or a list of such objects, for one call each.
	ListInputValue Kind = "list_input_value"

	// ListInputFromScanUnit gives inputs of a type's list call that take a fact of the scan
	// unit: Partition, Region or Account.
	ListInputFromScanUnit Kind = "list_input_from_scan_unit"

	// ListInputFromCall gives inputs of a type's list call that take a member of what another
	// call lists.
	ListInputFromCall Kind = "list_input_from_call"

	// MoreParents gives types that a list input can also name, which the IAM Service
	// Reference does not have for the call. Its target is a type and an input.
	MoreParents Kind = "more_parents"

	// AcceptsArn says that an input takes an ARN where its pattern does not. Its target is an
	// API service, an operation and an input. Its value is true, as for every kind below that
	// says something.
	AcceptsArn Kind = "accepts_arn"

	// HoldsId says whether a member holds the unique ID of a resource, where its name says
	// something else. Its target is an API service, a structure and a member, as
	// "ec2:Route:GatewayId". Its value is a [Holding].
	HoldsId Kind = "holds_id"

	// UniqueIdField gives the member that holds the ID which AWS never gives again.
	UniqueIdField Kind = "unique_id_field"

	// UnstableCreationTime says that a type's creation time can change.
	UnstableCreationTime Kind = "unstable_creation_time"

	// OwnerInArn says that the account part of a type's ARN names its owner.
	OwnerInArn Kind = "owner_in_arn"

	// Volatile gives the paths that change while the resource stays the same. A path starts at
	// the resource, wherever an answer has it.
	Volatile Kind = "volatile"

	// Ordered gives the lists whose order is content. A path starts as one of [Volatile] does.
	Ordered Kind = "ordered"

	// NotSaved gives the paths of an answer that are never stored. Its target is an IAM
	// action.
	NotSaved Kind = "not_saved"

	// AskedOnlyWith gives the member that a listed item must have for a read to be asked. Its
	// target is the IAM action of the read.
	AskedOnlyWith Kind = "asked_only_with"

	// ItemIsParent gives the values of members that tell an item which is the parent itself.
	ItemIsParent Kind = "item_is_parent"

	// OnlyItemsWith gives a member that an item must have to be one of the type.
	OnlyItemsWith Kind = "only_items_with"

	// EmptyWhen gives the code of the error with which AWS answers the list call where there
	// is nothing to list.
	EmptyWhen Kind = "empty_when"

	// CallRegion gives the one Region whose endpoint answers for a type.
	CallRegion Kind = "call_region"
)

// Source is where a value of [ListInputFromCall] comes from: the member Path of each item
// that Operation lists.
type Source struct {
	Operation string `json:"operation"`
	Path      string `json:"path"`
}

// Holding is the value of [HoldsId]. Except has the values that get no edge at any reference path
// of a type that has the member: a word in place of an ID, as a route has local for its
// GatewayId, or an ID that two types share, as default in S3 Access Grants.
type Holding struct {
	Holds  bool     `json:"holds"`
	Except []string `json:"except,omitempty"`
}

// InputSets are the values of [ListInputValue]. Each element holds the inputs of one call.
type InputSets []map[string]jsontext.Value

// UnmarshalJSON reads one object of inputs, or a list of them.
func (s *InputSets) UnmarshalJSON(text []byte) error {
	if jsontext.Value(text).Kind() == '{' {
		var one map[string]jsontext.Value
		err := json.Unmarshal(text, &one)
		*s = InputSets{one}
		return err //nolint:wrapcheck // the decoder that calls this adds the place
	}
	var several []map[string]jsontext.Value
	err := json.Unmarshal(text, &several)
	*s = several
	return err //nolint:wrapcheck // the decoder that calls this adds the place
}

// Hint is one entry of the file.
type Hint struct {
	// Kind is what the hint says, and Target is what it says it about.
	Kind   Kind   `json:"kind"`
	Target string `json:"target"`

	// Value is the fact, in the form of the kind.
	Value jsontext.Value `json:"value"`

	// Why is one sentence: which rule or published file does not give the fact.
	Why string `json:"why"`

	// Source is the URL or the measurement that shows the fact.
	Source string `json:"source"`
}

// Read reads a file of hints. It gives [ErrBadHints] for text that is none, for a hint of an
// unknown kind, without a target, a why or a source, or with a value of another form than
// its kind's, and for two hints of one kind and target. The hints have to be in the order
// of kind and target.
func Read(text []byte) ([]Hint, error) {
	var hints []Hint
	if err := json.Unmarshal(text, &hints, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadHints, err)
	}
	for i, hint := range hints {
		if err := hint.check(); err != nil {
			return nil, fmt.Errorf("%w: the hint %s for %q: %w", ErrBadHints, hint.Kind, hint.Target, err)
		}
		if i > 0 && inOrder(hints[i-1], hint) >= 0 {
			return nil, fmt.Errorf("%w: the hint %s for %q does not come after the one before it in order", ErrBadHints, hint.Kind, hint.Target)
		}
	}
	return hints, nil
}

// inOrder compares two hints by kind and target.
func inOrder(a, b Hint) int {
	return slices.Compare([]string{string(a.Kind), a.Target}, []string{string(b.Kind), b.Target})
}

// check returns what is wrong with a hint by itself.
func (h Hint) check() error {
	if h.Target == "" || h.Why == "" || h.Source == "" {
		return errors.New("it has to have a target, a why and a source")
	}
	into := h.Kind.value()
	if into == nil {
		return errors.New("there is no such kind")
	}
	if err := json.Unmarshal(h.Value, into, json.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("its value has another form than its kind's: %w", err)
	}
	if says, isBool := into.(*bool); isBool && !*says {
		return errors.New("its value has to be true: a fact that does not hold needs no hint")
	}
	return nil
}

// value returns a place for a value of the kind, or nil for a kind that there is not.
func (k Kind) value() any {
	switch k {
	case FieldFor, BelongsTo, SameResourceAs, IamResource, ResourceIdField, ParentField, UniqueIdField, OnlyItemsWith, AskedOnlyWith, EmptyWhen, CallRegion:
		return new(string)
	case ItemsPath, ChildKey, MoreParents, Volatile, Ordered, NotSaved:
		return new([]string)
	case AcceptsArn, UnstableCreationTime, OwnerInArn:
		return new(bool)
	case ListInputFromScanUnit, ItemIsParent:
		return new(map[string]string)
	case ListInputValue:
		return new(InputSets)
	case HoldsId:
		return new(Holding)
	case ListInputFromCall:
		return new(map[string]Source)
	default:
		return nil
	}
}

// Set are hints that are looked up while the generator plans. It notes which were used, so
// it is not safe for use by several goroutines.
type Set struct {
	hints map[Kind]map[string]jsontext.Value
	used  map[Kind]map[string]bool
}

// NewSet returns the set of hints that [Read] gave.
func NewSet(hints []Hint) *Set {
	set := &Set{hints: map[Kind]map[string]jsontext.Value{}, used: map[Kind]map[string]bool{}}
	for _, hint := range hints {
		if set.hints[hint.Kind] == nil {
			set.hints[hint.Kind], set.used[hint.Kind] = map[string]jsontext.Value{}, map[string]bool{}
		}
		set.hints[hint.Kind][hint.Target] = hint.Value
	}
	return set
}

// Lookup returns the value of a hint, and reports whether there is one. T is the form of
// the kind's value. It notes that the hint was used.
func Lookup[T any](set *Set, kind Kind, target string) (T, bool) {
	var value T
	text, has := set.hints[kind][target]
	if !has {
		return value, false
	}
	set.used[kind][target] = true
	if err := json.Unmarshal(text, &value); err != nil {
		// Read has decoded the value in this form already.
		panic(fmt.Sprintf("the hint %s for %s: %v", kind, target, err))
	}
	return value, true
}

// Unused returns the hints that no [Lookup] asked for, each as its kind and target, in
// order.
func (s *Set) Unused() []string {
	var unused []string
	for kind, targets := range s.hints {
		for target := range targets {
			if !s.used[kind][target] {
				unused = append(unused, string(kind)+" "+target)
			}
		}
	}
	slices.Sort(unused)
	return unused
}

// Denied is an entry of a deny-list.
type Denied struct {
	// Operation is the IAM action of the operation, as "ec2:GetPasswordData".
	Operation string `json:"operation"`
	Why       string `json:"why"`
	Source    string `json:"source"`
}

// ReadDenied reads a deny-list, which may be empty. It gives [ErrBadHints] for text that is
// none, and for an entry without an operation, a why or a source.
func ReadDenied(text []byte) ([]Denied, error) {
	var list []Denied
	if err := json.Unmarshal(text, &list, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("%w: a deny-list: %w", ErrBadHints, err)
	}
	for _, denied := range list {
		if !strings.Contains(denied.Operation, ":") || denied.Why == "" || denied.Source == "" {
			return nil, fmt.Errorf("%w: a deny-list: the entry %q has to have an operation with its service, a why and a source", ErrBadHints, denied.Operation)
		}
	}
	return list, nil
}

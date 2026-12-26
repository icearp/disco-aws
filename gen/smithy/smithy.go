// Package smithy reads the API models that AWS's SDK for Go is built from. They are in
// the JSON form of Smithy, AWS's language for describing an API
// (https://smithy.io/2.0/spec/json-ast.html).
package smithy

import (
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrBadModel is the error of text that is no API model this package can read.
var ErrBadModel = errors.New("not an API model that the generator can read")

// Kind is the kind of a shape.
type Kind string

// The kinds of shape that a rule asks for. A shape of another kind has the name that
// Smithy gives it.
const (
	Structure Kind = "structure"
	List      Kind = "list"
	Map       Kind = "map"
	String    Kind = "string"
	Timestamp Kind = "timestamp"
	Boolean   Kind = "boolean"
	Integer   Kind = "integer"
	Long      Kind = "long"
	Double    Kind = "double"
	Blob      Kind = "blob"
)

// Shape is a type of value in an API: an input, an answer or a part of one. Two values
// have the same shape when their pointers are equal.
type Shape struct {
	// Name is the shape's name in the model.
	Name string

	// Kind is the shape's kind. A union is a Structure, a set is a List and an enumeration
	// of text is a String.
	Kind Kind

	// Members are the members of a Structure, in the order of the model.
	Members []Member

	// Element is what a List holds, and Key and Value are what a Map holds.
	Element, Key, Value *Shape

	// Enum are the values that a String can have, where the model limits them.
	Enum []string

	// Union says that a Structure is a union: a value has exactly one of the members.
	Union bool

	// Pattern is the regular expression that the model gives for a String, or empty.
	Pattern string

	// Max is the largest value that the model allows for a number, or zero where it says none.
	Max int64

	// Sensitive says that the model marks the shape as one whose value is not to be shown.
	Sensitive bool
}

// Member is one member of a Structure.
type Member struct {
	Name     string
	Shape    *Shape
	Required bool

	// Default says that a member that is left out is zero, false or empty by the model. The SDK
	// has a plain value for such a member, and a pointer for one with any other default.
	Default bool
}

// Member returns the member with a name, and reports whether the shape has one.
func (s *Shape) Member(name string) (Member, bool) {
	at := slices.IndexFunc(s.Members, func(m Member) bool { return m.Name == name })
	if at < 0 {
		return Member{}, false
	}
	return s.Members[at], true
}

// Operation is one operation of an API.
type Operation struct {
	// Service is the name of the API service, as [Read] was given it.
	Service string

	// Name is the operation's name.
	Name string

	// Input and Output are Structures. One that the operation does not have has no members.
	Input, Output *Shape

	// Items leads to the items of a page, where the model says that the operation answers in
	// pages and which member holds them. It is empty otherwise.
	Items []string

	// TokenInput and TokenOutput are the members that hold the token of a page, where the
	// model says that the operation answers in pages. They are empty otherwise.
	TokenInput, TokenOutput string

	// SizeInput is the member that says how many items a page has, or empty where the model
	// names none.
	SizeInput string

	// Deprecated says that the model marks the operation as one not to use.
	Deprecated bool
}

// Model is one API model.
type Model struct {
	// Service is the name of the API service, as [Read] was given it.
	Service string

	// SigningName is the name that a request is signed for. AWS uses it as the prefix of the
	// service's IAM actions.
	SigningName string

	// Title is the service's name for a reader, as "AWS Key Management Service".
	Title string

	// Operations are the operations, in the order of their names.
	Operations []*Operation
}

// Read reads the text of the API model of a service. It gives [ErrBadModel] for text that
// it cannot read.
func Read(service string, text []byte) (*Model, error) {
	var file modelFile
	if err := json.Unmarshal(text, &file); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrBadModel, service, err)
	}
	r := reader{file: file, shapes: map[string]*Shape{}}
	model := &Model{Service: service}
	// The service says what holds for the pages of every operation, so it comes first.
	for _, id := range file.ids("service") {
		model.SigningName = r.trait(file.Shapes[id], "aws.auth#sigv4").Name
		model.Title = r.text(file.Shapes[id].Traits["smithy.api#title"])
		r.pages = r.trait(file.Shapes[id], "smithy.api#paginated")
	}
	for _, id := range file.ids("operation") {
		operation := r.operation(service, id)
		if ItemShape(operation.Output, operation.Items) == nil {
			r.errs = append(r.errs, fmt.Errorf("the operation %s has its items at %q, where its answer has none", operation.Name, operation.Items))
		}
		model.Operations = append(model.Operations, operation)
	}
	if model.SigningName == "" {
		r.errs = append(r.errs, errors.New("it has no service with a signing name"))
	}
	if err := errors.Join(r.errs...); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrBadModel, service, err)
	}
	return model, nil
}

// ItemShape returns the shape of the items that a path of members leads to from an answer,
// through each list on the way. It returns nil for a path that the answer does not have.
func ItemShape(answer *Shape, path []string) *Shape {
	shape := answer
	for _, name := range path {
		member, has := shape.Member(name)
		if !has {
			return nil
		}
		shape = member.Shape
		if shape.Kind == List {
			shape = shape.Element
		}
	}
	return shape
}

// modelFile is the JSON form of a model.
type modelFile struct {
	Shapes map[string]shapeFile `json:"shapes"`
}

// ids returns the IDs of the shapes of a type of Smithy's, in order.
func (f modelFile) ids(smithyType string) []string {
	var ids []string
	for id, shape := range f.Shapes {
		if shape.Type == smithyType {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

type shapeFile struct {
	Type    string                    `json:"type"`
	Members members                   `json:"members"`
	Member  target                    `json:"member"`
	Key     target                    `json:"key"`
	Value   target                    `json:"value"`
	Input   target                    `json:"input"`
	Output  target                    `json:"output"`
	Traits  map[string]jsontext.Value `json:"traits"`
}

type target struct {
	Target string                    `json:"target"`
	Traits map[string]jsontext.Value `json:"traits"`
}

// members are the members of a shape in the order of the file, which a Go map does not
// keep.
type members []namedTarget

type namedTarget struct {
	name string
	target
}

// UnmarshalJSONFrom reads an object of members.
func (m *members) UnmarshalJSONFrom(from *jsontext.Decoder) error {
	if token, err := from.ReadToken(); err != nil || token.Kind() != '{' {
		return errors.Join(errors.New("the members of a shape are no object"), err)
	}
	for from.PeekKind() != '}' {
		name, err := from.ReadToken()
		if err != nil {
			return fmt.Errorf("read the name of a member: %w", err)
		}
		member := namedTarget{name: name.String()}
		if err := json.UnmarshalDecode(from, &member.target); err != nil {
			return fmt.Errorf("read the member %s: %w", member.name, err)
		}
		*m = append(*m, member)
	}
	if _, err := from.ReadToken(); err != nil {
		return fmt.Errorf("read the end of the members: %w", err)
	}
	return nil
}

// traitValue holds the members of the traits that this package reads.
type traitValue struct {
	Name        string `json:"name"`
	Items       string `json:"items"`
	InputToken  string `json:"inputToken"`
	OutputToken string `json:"outputToken"`
	PageSize    string `json:"pageSize"`
	Max         int64  `json:"max"`
}

// reader turns the shapes of a file into Shapes, each once.
type reader struct {
	file   modelFile
	shapes map[string]*Shape
	pages  traitValue
	errs   []error
}

// trait returns the members of an object that is a trait of a shape. They are empty where
// the shape does not have the trait.
func (r *reader) trait(shape shapeFile, name string) traitValue {
	var value traitValue
	if text, has := shape.Traits[name]; has {
		if err := json.Unmarshal(text, &value); err != nil {
			r.errs = append(r.errs, fmt.Errorf("the trait %s: %w", name, err))
		}
	}
	return value
}

// operation returns the operation with an ID.
func (r *reader) operation(service, id string) *Operation {
	file := r.file.Shapes[id]
	_, deprecated := file.Traits["smithy.api#deprecated"]
	operation := &Operation{
		Service: service, Name: shortName(id), Deprecated: deprecated,
		Input: r.structure(file.Input.Target), Output: r.structure(file.Output.Target),
	}
	if _, paged := file.Traits["smithy.api#paginated"]; paged {
		pages := r.trait(file, "smithy.api#paginated")
		if items := cmp.Or(pages.Items, r.pages.Items); items != "" {
			operation.Items = strings.Split(items, ".")
		}
		operation.TokenInput = cmp.Or(pages.InputToken, r.pages.InputToken)
		operation.TokenOutput = cmp.Or(pages.OutputToken, r.pages.OutputToken)
		operation.SizeInput = cmp.Or(pages.PageSize, r.pages.PageSize)
	}
	return operation
}

// structure returns the shape of an input or an answer, which may be absent.
func (r *reader) structure(id string) *Shape {
	if id == "" {
		return &Shape{Kind: Structure}
	}
	return r.shape(id)
}

// shape returns the shape with an ID. A shape can hold itself, so it is noted before what
// it holds is read.
func (r *reader) shape(id string) *Shape {
	if known, has := r.shapes[id]; has {
		return known
	}
	shape := &Shape{Name: shortName(id)}
	r.shapes[id] = shape
	file, has := r.file.Shapes[id]
	if !has {
		shape.Kind = r.prelude(id)
		return shape
	}
	shape.Kind = kindOf(file.Type)
	shape.Union = file.Type == "union"
	_, shape.Sensitive = file.Traits["smithy.api#sensitive"]
	shape.Pattern = r.text(file.Traits["smithy.api#pattern"])
	if _, has := file.Traits["smithy.api#enum"]; has {
		r.errs = append(r.errs, fmt.Errorf("%s lists its values in the trait smithy.api#enum, which Smithy 2.0 replaced by a shape", id))
	}
	switch shape.Kind {
	case Structure:
		for _, member := range file.Members {
			_, required := member.Traits["smithy.api#required"]
			shape.Members = append(shape.Members, Member{Name: member.name, Shape: r.shape(member.Target), Required: required, Default: hasDefault(member.Traits)})
		}
	case List:
		shape.Element = r.shape(file.Member.Target)
	case Map:
		shape.Key, shape.Value = r.shape(file.Key.Target), r.shape(file.Value.Target)
	case String:
		shape.Enum = r.enum(file)
	case Integer:
		shape.Max = r.trait(file, "smithy.api#range").Max
	case Timestamp, Boolean, Long, Double, Blob:
		// They hold no other shape, like every kind that has no name here.
	}
	return shape
}

// hasDefault reports whether the traits of a member give it an empty value for when it is left
// out.
// The trait clientOptional tells a client to act as if they did not.
func hasDefault(traits map[string]jsontext.Value) bool {
	value, has := traits["smithy.api#default"]
	_, optional := traits["smithy.api#clientOptional"]
	return has && !optional && slices.Contains([]string{"0", "false", `""`, "[]", "{}"}, string(value))
}

// enum returns the values of an enumeration of text, in the order of the model.
func (r *reader) enum(file shapeFile) []string {
	var values []string
	for _, member := range file.Members {
		values = append(values, r.text(member.Traits["smithy.api#enumValue"]))
	}
	return values
}

// text returns a trait's value that is text, and empty text for a trait that is absent.
func (r *reader) text(value jsontext.Value) string {
	if value == nil {
		return ""
	}
	var text string
	if err := json.Unmarshal(value, &text); err != nil {
		r.errs = append(r.errs, fmt.Errorf("a trait that has to be text: %w", err))
	}
	return text
}

// kindOf returns the kind of a shape with a type of Smithy's.
func kindOf(smithyType string) Kind {
	switch smithyType {
	case "union":
		return Structure
	case "set":
		return List
	case "enum":
		return String
	case "intEnum":
		// The SDK has a plain int32 for it.
		return Integer
	default:
		return Kind(smithyType)
	}
}

// prelude returns the kind of a shape that every model has without defining it, such as
// smithy.api#String or smithy.api#PrimitiveLong.
func (r *reader) prelude(id string) Kind {
	name, isPrelude := strings.CutPrefix(id, "smithy.api#")
	if !isPrelude {
		r.errs = append(r.errs, fmt.Errorf("it names the shape %s, which it does not have", id))
	}
	if name == "Unit" {
		return Structure
	}
	return Kind(strings.ToLower(strings.TrimPrefix(name, "Primitive")))
}

// shortName returns the name in a shape's ID, which is what follows its namespace.
func shortName(id string) string {
	_, name, _ := strings.Cut(id, "#")
	return name
}

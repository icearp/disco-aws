package planner_test

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco-aws/gen/hints"
	"github.com/icearp/disco-aws/gen/planner"
	"github.com/icearp/disco-aws/gen/published"
	"github.com/icearp/disco-aws/gen/smithy"
	"github.com/icearp/disco-aws/internal/plan"
)

// The tests of this package plan the types of a made-up service, Zoo, whose IAM prefix is
// zoo. A test says which operations it has, which ARN formats, and which handlers a type's
// CloudFormation schema names. The IAM Service Reference is made from the operations: each
// has an action of its own name.

// zoo returns the inputs with the types and the operations of the service.
func zoo(schemas []published.Schema, operations ...*smithy.Operation) planner.Inputs {
	// Cases that run at the same time share operations, so each gets copies.
	for i, shared := range operations {
		copied := *shared
		copied.Service = "zoo"
		operations[i] = &copied
	}
	in := planner.Inputs{
		Services:   []planner.Service{{Namespace: "AWS::Zoo::", Prefix: "zoo"}},
		Models:     []*smithy.Model{{Service: "zoo", SigningName: "zoo", Operations: operations}},
		References: []*published.Reference{{Service: "zoo", Formats: map[string][]string{"none": nil}}},
		Schemas:    schemas,
		Regions:    []string{"us-east-1", "us-west-2"},
	}
	for _, operation := range operations {
		reads := slices.ContainsFunc([]string{"List", "Get", "Describe", "Search"}, func(verb string) bool { return strings.HasPrefix(operation.Name, verb) })
		in.References[0].Actions = append(in.References[0].Actions, published.Action{Name: "zoo:" + operation.Name, Writes: !reads})
	}
	return in
}

// format adds the ARN format of a resource to the inputs, with the text after the account.
func format(in planner.Inputs, resource, rest string) {
	in.References[0].Formats[resource] = []string{"arn:${Partition}:zoo:${Region}:${Account}:" + rest}
}

// actsOn makes the IAM action of an operation act on some resources.
func actsOn(in planner.Inputs, operation string, resources ...string) {
	for i, action := range in.References[0].Actions {
		if action.Name == "zoo:"+operation {
			in.References[0].Actions[i].Resources = resources
		}
	}
}

// addHint adds a hint to the inputs.
func addHint(t *testing.T, in *planner.Inputs, kind hints.Kind, target string, value any) {
	t.Helper()

	text, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("write the value of a hint: %v", err)
	}
	in.Hints = append(in.Hints, hints.Hint{Kind: kind, Target: target, Value: jsontext.Value(text), Why: "made up", Source: "made up"})
}

// schema returns the schema of the type Zoo::name whose list and read handlers name some
// operations, each list as "ListCages GetCage".
func schema(name, list, read string) published.Schema {
	made := published.Schema{Type: "AWS::Zoo::" + name, Handlers: map[string][]string{}}
	for handler, operations := range map[string]string{"list": list, "read": read} {
		for operation := range strings.FieldsSeq(operations) {
			if !strings.Contains(operation, ":") {
				operation = "zoo:" + operation
			}
			made.Handlers[handler] = append(made.Handlers[handler], operation)
		}
	}
	return made
}

// operation returns an operation with the inputs and the answer.
func operation(name string, inputs, answer []smithy.Member) *smithy.Operation {
	return &smithy.Operation{Name: name, Input: structure(inputs...), Output: structure(answer...)}
}

// members returns its arguments, for the inputs or the answer of an operation.
func members(some ...smithy.Member) []smithy.Member { return some }

// structure returns a shape with members.
func structure(some ...smithy.Member) *smithy.Shape {
	return &smithy.Shape{Kind: smithy.Structure, Members: some}
}

// text returns a member that holds text.
func text(name string) smithy.Member {
	return smithy.Member{Name: name, Shape: &smithy.Shape{Kind: smithy.String}}
}

// of returns a member with a shape.
func of(name string, shape *smithy.Shape) smithy.Member {
	return smithy.Member{Name: name, Shape: shape}
}

// needs returns a member as a required one.
func needs(member smithy.Member) smithy.Member {
	member.Required = true
	return member
}

// listOf returns a member that is a list of structures with some members.
func listOf(name string, some ...smithy.Member) smithy.Member {
	return of(name, &smithy.Shape{Kind: smithy.List, Element: structure(some...)})
}

// texts returns a member that is a list of text.
func texts(name string) smithy.Member {
	return of(name, &smithy.Shape{Kind: smithy.List, Element: &smithy.Shape{Kind: smithy.String}})
}

// tags returns a member that is a list of tags.
func tags(name string) smithy.Member { return listOf(name, text("Key"), text("Value")) }

// run plans the inputs, and fails the test for an error.
func run(t *testing.T, in planner.Inputs) (map[string]plan.Plan, planner.Report) {
	t.Helper()

	plans, report, err := planner.Run(in)
	if err != nil {
		t.Fatalf("Run gave the error %v", err)
	}
	byType := map[string]plan.Plan{}
	for _, one := range plans {
		byType[strings.TrimPrefix(one.Type, "AWS::Zoo::")] = one
	}
	return byType, report
}

// refused fails the test where planning the inputs does not give an error of a kind, or
// gives a plan with it.
func refused(t *testing.T, in planner.Inputs, want error) {
	t.Helper()

	plans, _, err := planner.Run(in)
	if !errors.Is(err, want) || plans != nil {
		t.Errorf("Run gave %d plans and the error %v, want none and %v", len(plans), err, want)
	}
}

// same fails the test where two values are not the same JSON.
func same(t *testing.T, what string, got, want any) {
	t.Helper()

	gotText, err := json.Marshal(got, json.Deterministic(true))
	if err != nil {
		t.Fatalf("write %s: %v", what, err)
	}
	wantText, err := json.Marshal(want, json.Deterministic(true))
	if err != nil {
		t.Fatalf("write what %s has to be: %v", what, err)
	}
	if string(gotText) != string(wantText) {
		t.Errorf("%s: got %s, want %s", what, gotText, wantText)
	}
}

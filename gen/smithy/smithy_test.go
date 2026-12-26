package smithy_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco-aws/gen/smithy"
)

// zoo is the model of a service with three operations. ListCages and ListNotes answer in pages.
// The service says where a page's token and items are, and ListCages says otherwise for its
// items.
const zoo = `{"smithy": "2.0", "shapes": {
	"zoo#Zoo": {"type": "service", "traits": {"smithy.api#title": "The Zoo", "aws.auth#sigv4": {"name": "zoo"}, "smithy.api#paginated": {"inputToken": "Next", "outputToken": "Next", "items": "Answer", "pageSize": "Most"}}},
	"zoo#ListNotes": {"type": "operation", "input": {"target": "zoo#ListCagesInput"}, "output": {"target": "zoo#ListCagesOutput"}, "traits": {"smithy.api#paginated": {}}},
	"zoo#ListCages": {"type": "operation", "input": {"target": "zoo#ListCagesInput"}, "output": {"target": "zoo#ListCagesOutput"}, "traits": {"smithy.api#paginated": {"items": "Answer.Cages", "outputToken": "Rest"}}},
	"zoo#FeedAll": {"type": "operation", "input": {"target": "smithy.api#Unit"}, "output": {"target": "smithy.api#Unit"}, "traits": {"smithy.api#deprecated": {}}},
	"zoo#ListCagesInput": {"type": "structure", "members": {
		"Size": {"target": "zoo#Size", "traits": {"smithy.api#required": {}}}, "Name": {"target": "zoo#Name"}, "Next": {"target": "smithy.api#String"}, "Most": {"target": "zoo#Most"}}},
	"zoo#Most": {"type": "integer", "traits": {"smithy.api#range": {"min": 1, "max": 50}}},
	"zoo#ListCagesOutput": {"type": "structure", "members": {"Answer": {"target": "zoo#Answer"}}},
	"zoo#Answer": {"type": "structure", "members": {"Cages": {"target": "zoo#Cages"}, "Notes": {"target": "zoo#Notes"}}},
	"zoo#Cages": {"type": "list", "member": {"target": "zoo#Cage"}},
	"zoo#Cage": {"type": "structure", "members": {"Inner": {"target": "zoo#Cages"}, "Code": {"target": "zoo#Code"}, "Built": {"target": "smithy.api#Timestamp"},
		"Open": {"target": "smithy.api#Boolean", "traits": {"smithy.api#default": false}}, "Clean": {"target": "smithy.api#Boolean", "traits": {"smithy.api#default": null}}, "Wide": {"target": "smithy.api#Integer", "traits": {"smithy.api#default": 50}}, "Holes": {"target": "smithy.api#Integer", "traits": {"smithy.api#default": 0}},
		"Dry": {"target": "smithy.api#Boolean", "traits": {"smithy.api#default": false, "smithy.api#clientOptional": {}}}, "Food": {"target": "zoo#Food"}, "Doors": {"target": "zoo#Doors"}}},
	"zoo#Doors": {"type": "intEnum", "members": {"ONE": {"target": "smithy.api#Unit", "traits": {"smithy.api#enumValue": 1}}}},
	"zoo#Food": {"type": "union", "members": {"Meat": {"target": "smithy.api#String"}, "Fish": {"target": "smithy.api#String"}}},
	"zoo#Notes": {"type": "map", "key": {"target": "smithy.api#String"}, "value": {"target": "zoo#Code"}},
	"zoo#Code": {"type": "string", "traits": {"smithy.api#sensitive": {}}},
	"zoo#Name": {"type": "string", "traits": {"smithy.api#pattern": "^[a-z]+$"}},
	"zoo#Size": {"type": "enum", "members": {"BIG": {"target": "smithy.api#Unit", "traits": {"smithy.api#enumValue": "big"}}, "SMALL": {"target": "smithy.api#Unit", "traits": {"smithy.api#enumValue": "small"}}}}
}}`

// TestRead covers "The API models" as an input of the generator in part 2 of "Provider
// plugin code structure" in the design: what the rules ask of a model.
func TestRead(t *testing.T) {
	t.Parallel()

	model, err := smithy.Read("zoopackage", []byte(zoo))
	if err != nil {
		t.Fatalf("Read gave the error %v", err)
	}
	if model.Service != "zoopackage" || model.SigningName != "zoo" || len(model.Operations) != 3 {
		t.Fatalf("Read gave the service %q, the signing name %q and %d operations, want zoopackage, zoo and 3", model.Service, model.SigningName, len(model.Operations))
	}
	feed, list := model.Operations[0], model.Operations[1]
	if feed.Name != "FeedAll" || !feed.Deprecated || len(feed.Input.Members)+len(feed.Output.Members) != 0 {
		t.Errorf("Read gave %+v first, want the deprecated FeedAll with no member", feed)
	}
	if list.Name != "ListCages" || list.Deprecated || !slices.Equal(list.Items, []string{"Answer", "Cages"}) {
		t.Errorf("Read gave %+v, want ListCages with its items at Answer, Cages", list)
	}

	if notes := model.Operations[2]; !slices.Equal(notes.Items, []string{"Answer"}) {
		t.Errorf("ListNotes has its items at %q, want Answer, which the service says", notes.Items)
	}

	if model.Title != "The Zoo" || feed.TokenOutput != "" || list.TokenInput != "Next" || list.TokenOutput != "Rest" {
		t.Errorf("Read gave the title %q and the tokens %q, %q and %q, want The Zoo, none, Next and Rest", model.Title, feed.TokenOutput, list.TokenInput, list.TokenOutput)
	}

	if most, _ := list.Input.Member("Most"); list.SizeInput != "Most" || most.Shape.Max != 50 {
		t.Errorf("Read gave %q for the size of a page, of %+v, want Most, of 50 at most", list.SizeInput, most.Shape)
	}

	size, name := list.Input.Members[0], list.Input.Members[1]
	if size.Name != "Size" || !size.Required || size.Shape.Kind != smithy.String || !slices.Equal(size.Shape.Enum, []string{"big", "small"}) {
		t.Errorf("the first input is %+v of %+v, want the required Size, text of two values", size, size.Shape)
	}
	if name.Required || name.Shape.Pattern != "^[a-z]+$" {
		t.Errorf("the second input is %+v of %+v, want an optional one with a pattern", name, name.Shape)
	}

	cage := smithy.ItemShape(list.Output, list.Items)
	inner, _ := cage.Member("Inner")
	code, _ := cage.Member("Code")
	built, _ := cage.Member("Built")
	if inner.Shape.Element != cage || !code.Shape.Sensitive || built.Shape.Kind != smithy.Timestamp {
		t.Errorf("a cage is %+v, want one that holds cages, a sensitive code and a time", cage)
	}
	for name, want := range map[string]bool{"Open": true, "Clean": false, "Dry": false, "Code": false, "Wide": false, "Holes": true} {
		if member, _ := cage.Member(name); member.Default != want {
			t.Errorf("the member %s has a default: %t, want %t", name, member.Default, want)
		}
	}
	if food, _ := cage.Member("Food"); !food.Shape.Union || food.Shape.Kind != smithy.Structure || cage.Union {
		t.Errorf("the food is %+v, want a union, and the cage none", food.Shape)
	}
	if doors, _ := cage.Member("Doors"); doors.Shape.Kind != smithy.Integer || len(doors.Shape.Enum) != 0 {
		t.Errorf("the doors are %+v, want a whole number", doors.Shape)
	}
	notes, _ := list.Output.Members[0].Shape.Member("Notes")
	if notes.Shape.Kind != smithy.Map || notes.Shape.Value != code.Shape {
		t.Errorf("the notes are %+v, want a map of codes", notes.Shape)
	}
}

// TestReadOfABadModel covers the same: a model that lacks what the rules ask for is an
// error, and not a service without it.
func TestReadOfABadModel(t *testing.T) {
	t.Parallel()

	for name, change := range map[string][2]string{
		"NoJSON":                 {`{"smithy"`, `{smithy`},
		"NoSigningName":          {`"aws.auth#sigv4"`, `"aws.auth#sigv5"`},
		"AMissingShape":          {`"zoo#Notes": {"type": "map"`, `"zoo#Words": {"type": "map"`},
		"ItemsThatAreNotThere":   {`"items": "Answer.Cages"`, `"items": "Answer.Lions"`},
		"APatternThatIsNoText":   {`"^[a-z]+$"`, `7`},
		"AnEnumValueThatIsAList": {`"smithy.api#enumValue": "big"`, `"smithy.api#enumValue": ["big"]`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if strings.Count(zoo, change[0]) != 1 {
				t.Fatalf("the model has %q %d times, want once", change[0], strings.Count(zoo, change[0]))
			}
			model, err := smithy.Read("zoo", []byte(strings.Replace(zoo, change[0], change[1], 1)))
			if !errors.Is(err, smithy.ErrBadModel) || model != nil {
				t.Errorf("Read gave the model %v and the error %v, want none and smithy.ErrBadModel", model, err)
			}
		})
	}
}

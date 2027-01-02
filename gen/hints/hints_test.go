package hints_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/icearp/disco-aws/gen/hints"
)

// entry returns a hint as JSON, with a why and a source.
func entry(kind, target, value string) string {
	return `{"kind": "` + kind + `", "target": "` + target + `", "value": ` + value + `, "why": "a", "source": "b"}`
}

// TestRead covers "The hint file" in part 5 of "Provider plugin code structure" in the
// design: the members of an entry, all required, the order, and the closed set of kinds with
// a form of value for each.
func TestRead(t *testing.T) {
	t.Parallel()

	good := entry("field_for", "ec2:NaclId", `"NetworkAclId"`)
	cases := []struct {
		name string
		text string
		good bool
	}{
		{"AMemberThatHoldsAnId", "[" + entry("holds_id", "b:c:d", `{"holds": true, "except": ["e"]}`) + "]", true},
		{"AMemberThatHoldsNoId", "[" + entry("holds_id", "b:c:d", `{"holds": false}`) + "]", true},
		{"TwoInOrder", "[" + entry("belongs_to", "b", `"c"`) + "," + good + "]", true},
		{"OutOfOrder", "[" + good + "," + entry("belongs_to", "b", `"c"`) + "]", false},
		{"OneTwice", "[" + good + "," + good + "]", false},
		{"AnUnknownKind", "[" + entry("belongs", "b", `"c"`) + "]", false},
		{"NoTarget", "[" + entry("belongs_to", "", `"c"`) + "]", false},
		{"NoWhy", "[" + strings.Replace(good, `"a"`, `""`, 1) + "]", false},
		{"NoSource", "[" + strings.Replace(good, `"b"`, `""`, 1) + "]", false},
		{"AnUnknownMember", "[" + strings.Replace(good, `"why"`, `"because"`, 1) + "]", false},
		{"AValueOfAnotherForm", "[" + entry("belongs_to", "b", `["c"]`) + "]", false},
		{"AFactThatDoesNotHold", "[" + entry("owner_in_arn", "b", `false`) + "]", false},
		{"OneSetOfInputs", "[" + entry("list_input_value", "b", `{"Owners": ["self"]}`) + "]", true},
		{"SeveralSetsOfInputs", "[" + entry("list_input_value", "b", `[{"Scope": "Local"}, {}]`) + "]", true},
		{"AnUnknownMemberOfASource", "[" + entry("list_input_from_call", "b", `{"Name": {"operation": "ListLayers", "field": "Name"}}`) + "]", false},
		{"NoList", "{}", false},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			read, err := hints.Read([]byte(one.text))
			if one.good && (err != nil || len(read) == 0) {
				t.Errorf("Read gave %d hints and the error %v, want hints", len(read), err)
			}
			if !one.good && (!errors.Is(err, hints.ErrBadHints) || read != nil) {
				t.Errorf("Read gave %d hints and the error %v, want none and hints.ErrBadHints", len(read), err)
			}
		})
	}
}

// TestSet covers "a hint is used by no plan" of the design: the set knows which of its hints
// were looked up.
func TestSet(t *testing.T) {
	t.Parallel()

	read, err := hints.Read([]byte("[" + entry("belongs_to", "b", `"c"`) + "," + entry("list_input_value", "b", `{"Owners": "self"}`) + "]"))
	if err != nil {
		t.Fatalf("Read gave the error %v", err)
	}
	set := hints.NewSet(read)
	if _, has := hints.Lookup[string](set, hints.BelongsTo, "other"); has {
		t.Error("Lookup has a hint for a target without one")
	}
	if sets, has := hints.Lookup[hints.InputSets](set, hints.ListInputValue, "b"); !has || len(sets) != 1 || string(sets[0]["Owners"]) != `"self"` {
		t.Errorf("Lookup gave %v, %t, want the one set of inputs", sets, has)
	}
	if unused := set.Unused(); len(unused) != 1 || unused[0] != "belongs_to b" {
		t.Errorf("Unused gave %q, want the hint that was not looked up", unused)
	}
}

// TestReadDenied covers "The two deny-lists" in part 5 of the same part of the design.
func TestReadDenied(t *testing.T) {
	t.Parallel()

	for text, good := range map[string]bool{
		`[]`: true,
		`[{"operation": "ec2:GetPasswordData", "why": "a", "source": "b"}]`:            true,
		`[{"operation": "GetPasswordData", "why": "a", "source": "b"}]`:                false,
		`[{"operation": "ec2:GetPasswordData", "why": "", "source": "b"}]`:             false,
		`[{"operation": "ec2:GetPasswordData", "why": "a", "source": ""}]`:             false,
		`[{"operation": "ec2:GetPasswordData", "why": "a", "source": "b", "more": 1}]`: false,
		``: false,
	} {
		if _, err := hints.ReadDenied([]byte(text)); good != (err == nil) || (!good && !errors.Is(err, hints.ErrBadHints)) {
			t.Errorf("ReadDenied of %s gave the error %v, want one: %t", text, err, !good)
		}
	}
}

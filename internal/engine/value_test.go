package engine_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/icearp/disco-aws/internal/engine"
)

// kind is an enumeration, as the SDK has them.
type kind string

// TestPut covers "Values that JSON has no type for" and "A nil member is left out, and an empty
// list stays an empty list" in part 3 of "Provider plugin code structure" in the design.
func TestPut(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 1, 2, 3, 4, 5, 600, time.FixedZone("made up", 3600))
	cases := []struct {
		name string
		put  func(engine.Object)
		want engine.Object
	}{
		{"Text", func(to engine.Object) { engine.Put(to, "A", new("b"), engine.Text) }, engine.Object{"A": "b"}},
		{"EmptyText", func(to engine.Object) { engine.Put(to, "A", new(""), engine.Text) }, engine.Object{"A": ""}},
		{"NoText", func(to engine.Object) { engine.Put[string](to, "A", nil, engine.Text) }, engine.Object{}},
		{"ATimeInUtc", func(to engine.Object) { engine.Put(to, "A", &at, engine.Time) }, engine.Object{"A": "2026-01-02T02:04:05.0000006Z"}},
		{"AnEnumeration", func(to engine.Object) { engine.PutEnum(to, "A", kind("b")) }, engine.Object{"A": "b"}},
		{"NoEnumeration", func(to engine.Object) { engine.PutEnum(to, "A", kind("")) }, engine.Object{}},
		{"Bytes", func(to engine.Object) { engine.PutBytes(to, "A", []byte("b")) }, engine.Object{"A": "Yg=="}},
		{"NoBytes", func(to engine.Object) { engine.PutBytes(to, "A", nil) }, engine.Object{}},
		{"AList", func(to engine.Object) { engine.PutList(to, "A", []string{"b", "c"}, engine.Text) }, engine.Object{"A": []engine.Value{"b", "c"}}},
		{"AnEmptyList", func(to engine.Object) { engine.PutList(to, "A", []string{}, engine.Text) }, engine.Object{"A": []engine.Value{}}},
		{"NoList", func(to engine.Object) { engine.PutList(to, "A", nil, engine.Text[string]) }, engine.Object{}},
		{"AMap", func(to engine.Object) { engine.PutMap(to, "A", map[kind]string{"b": "c"}, engine.Text) }, engine.Object{"A": engine.Object{"b": "c"}}},
		{"AnEmptyMap", func(to engine.Object) { engine.PutMap(to, "A", map[string]string{}, engine.Text) }, engine.Object{"A": engine.Object{}}},
		{"NoMap", func(to engine.Object) { engine.PutMap[string](to, "A", nil, engine.Text[string]) }, engine.Object{}},
		{
			"AListInAMap", func(to engine.Object) {
				engine.PutMap(to, "A", map[string][]string{"b": {"c"}}, engine.List(engine.Text[string]))
			},
			engine.Object{"A": engine.Object{"b": []engine.Value{"c"}}},
		},
		{"ATruthValue", func(to engine.Object) { engine.PutScalar(to, "A", new(true)) }, engine.Object{"A": true}},
		{"ANumber", func(to engine.Object) { engine.PutScalar(to, "A", new(int32(7))) }, engine.Object{"A": int64(7)}},
		{"ALongNumber", func(to engine.Object) { engine.PutScalar(to, "A", new(int64(1)<<62)) }, engine.Object{"A": int64(1) << 62}},
		{"ADecimal", func(to engine.Object) { engine.PutScalar(to, "A", new(0.5)) }, engine.Object{"A": 0.5}},
		{"NoNumber", func(to engine.Object) { engine.PutScalar(to, "A", (*int32)(nil)) }, engine.Object{}},
		{"APlainTruthValue", func(to engine.Object) { engine.PutScalar(to, "A", false) }, engine.Object{"A": false}},
		{"APlainNumber", func(to engine.Object) { engine.PutScalar(to, "A", int32(0)) }, engine.Object{"A": int64(0)}},
		{"APlainLongNumber", func(to engine.Object) { engine.PutScalar(to, "A", int64(7)) }, engine.Object{"A": int64(7)}},
		{"APlainDecimal", func(to engine.Object) { engine.PutScalar(to, "A", 0.5) }, engine.Object{"A": 0.5}},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			got := engine.Object{}
			one.put(got)
			if !reflect.DeepEqual(got, one.want) {
				t.Errorf("the object is %#v, want %#v", got, one.want)
			}
		})
	}
}

// TestPages covers "Paging" in the table of the same part of the design: the first page has no
// token, the last page names no next one, and an answer that is cut short with no token is an
// error, because "no response said it was partial" is what makes a list complete.
func TestPages(t *testing.T) {
	t.Parallel()

	if first, second := engine.Token(""), engine.Token("a"); first != nil || second == nil || *second != "a" {
		t.Errorf("the tokens are %v and %v, want none and a", first, second)
	}
	var none *bool
	for name, one := range map[string]struct {
		token *string
		cut   any
		want  string
		err   error
	}{
		"TheLast":            {},
		"TheLastThatSaysSo":  {cut: false},
		"TheLastByAPointer":  {cut: new(false)},
		"TheLastByNoPointer": {cut: none},
		"One":                {token: new("a"), want: "a"},
		"OneThatIsCut":       {token: new("a"), cut: true, want: "a"},
		"CutAndNoToken":      {cut: true, err: engine.ErrCutShort},
		"CutByAPointer":      {cut: new(true), err: engine.ErrCutShort},
		"CutAndAnEmptyToken": {token: new(""), cut: true, err: engine.ErrCutShort},
	} {
		if next, err := engine.NextPage(one.token, one.cut); next != one.want || !errors.Is(err, one.err) {
			t.Errorf("%s: NextPage gave %q and the error %v, want %q and %v", name, next, err, one.want, one.err)
		}
	}
}

// TestInputs covers "A value of the wrong kind is a generator fault" in the same part of the
// design.
func TestInputs(t *testing.T) {
	t.Parallel()

	in := engine.ReadInputs(engine.Object{"Name": "a", "All": true, "Kind": "b"})
	name, all, some := in.Text("Name"), in.Bool("All"), engine.EnumInput[kind](in, "Kind")
	if name == nil || *name != "a" || !all || some != "b" || in.Err() != nil {
		t.Errorf("the inputs are %v, %t and %q with the error %v, want a, true, b and none", name, all, some, in.Err())
	}
	in = engine.ReadInputs(engine.Object{})
	if name, all, some := in.Text("Name"), in.Bool("All"), engine.EnumInput[kind](in, "Kind"); name != nil || all || some != "" || in.Err() != nil {
		t.Errorf("the inputs of an empty call are %v, %t and %q with the error %v, want nothing", name, all, some, in.Err())
	}
	in = engine.ReadInputs(engine.Object{"Name": int64(1)})
	if name := in.Text("Name"); name != nil || !errors.Is(in.Err(), engine.ErrInput) {
		t.Errorf("a number for a text gives %v and the error %v, want nothing and engine.ErrInput", name, in.Err())
	}
	if err := engine.ReadInputs(engine.Object{"Name": "a"}).Err(); !errors.Is(err, engine.ErrInput) {
		t.Errorf("an input that the stub did not ask for gives the error %v, want engine.ErrInput", err)
	}
}

// TestListInputs covers the same for whole numbers and lists.
func TestListInputs(t *testing.T) {
	t.Parallel()

	type filter struct {
		Name   *string
		Values []string
	}
	in := engine.ReadInputs(engine.Object{
		"Max": int64(5), "Size": int64(6), "Ids": []engine.Value{"a", "b"}, "Filters": []engine.Value{engine.Object{"Name": "state", "Values": []engine.Value{"active"}}},
	})
	highest, size, ids, filters := in.Int32("Max"), in.Int32OrZero("Size"), in.Texts("Ids"), engine.Structures[filter](in, "Filters")
	if err := in.Err(); err != nil || highest == nil || *highest != 5 || size != 6 || !slices.Equal(ids, []string{"a", "b"}) {
		t.Fatalf("the inputs are %v, %d and %q with the error %v, want 5, 6, a and b", highest, size, ids, err)
	}
	if len(filters) != 1 || filters[0].Name == nil || *filters[0].Name != "state" || !slices.Equal(filters[0].Values, []string{"active"}) {
		t.Errorf("the filters are %+v, want the one for the state", filters)
	}
	in = engine.ReadInputs(engine.Object{})
	if in.Int32("Max") != nil || in.Int32OrZero("Size") != 0 || in.Texts("Ids") != nil || in.Err() != nil {
		t.Errorf("an empty call has inputs, or the error %v, want nothing", in.Err())
	}
	for name, given := range map[string]engine.Value{"Max": int64(1) << 40, "Ids": []engine.Value{int64(1)}, "Filters": []engine.Value{engine.Object{"Label": "state"}}} {
		in = engine.ReadInputs(engine.Object{name: given})
		map[string]func(){"Max": func() { in.Int32(name) }, "Ids": func() { in.Texts(name) }, "Filters": func() { engine.Structures[filter](in, name) }}[name]()
		if err := in.Err(); !errors.Is(err, engine.ErrInput) {
			t.Errorf("the input %s of %v gives the error %v, want engine.ErrInput", name, given, err)
		}
	}
}

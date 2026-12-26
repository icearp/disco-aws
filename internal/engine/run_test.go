package engine_test

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/engine"
	"github.com/icearp/disco-aws/internal/plan"
)

// The tests of this file run made-up plans of a service, zoo, on made-up answers.

const (
	account = "123456789012"
	leoArn  = "arn:aws:zoo::" + account + ":cage/leo"
	mayaArn = "arn:aws:zoo::" + account + ":cage/maya"
)

// The errors that the made-up service gives.
var (
	errDenied = errors.New("the identity may not do it")
	errGone   = errors.New("there is no such cage")
	errNone   = errors.New("the cage has no such setting")
	errOther  = errors.New("the service is broken")
)

// codedError is an error with a code of the service.
type codedError string

func (e codedError) Error() string { return "the service says " + string(e) }

func (e codedError) ErrorCode() string { return string(e) }

// classify sorts the errors of the made-up service.
func classify(_ string, err error) (engine.Outcome, error) {
	switch {
	case errors.Is(err, errDenied):
		return engine.Denied, fmt.Errorf("%w: %w", plugin.ErrAccessDenied, err)
	case errors.Is(err, errGone):
		return engine.Gone, err
	case errors.Is(err, errNone):
		return engine.NotConfigured, err
	default:
		return engine.Fatal, fmt.Errorf("%w: %w", plugin.ErrUnavailable, err)
	}
}

// page is one page of an answer, or an error in its place.
type page struct {
	out engine.Object
	err error
}

// service answers each call by its operation and its inputs, as "GetCage Name=leo", with the
// pages in turn. It notes what it was asked.
type service struct {
	pages map[string][]page
	asked []string
}

func (s *service) call(_, operation string) engine.Call {
	if !slices.ContainsFunc(slices.Collect(maps.Keys(s.pages)), func(key string) bool { return strings.HasPrefix(key, operation) }) {
		return nil
	}
	return func(_ context.Context, in engine.Object, token string) (engine.Object, string, error) {
		key := operation
		for _, name := range slices.Sorted(maps.Keys(in)) {
			key += fmt.Sprintf(" %s=%v", name, in[name])
		}
		at := len(token)
		s.asked = append(s.asked, key+strings.Repeat(" next", at))
		pages, has := s.pages[key]
		if !has {
			return nil, "", fmt.Errorf("%w: %s", errOther, key)
		}
		next := ""
		if at < len(pages)-1 {
			next = strings.Repeat("x", at+1)
		}
		return maps.Clone(pages[at].out), next, pages[at].err
	}
}

// answer returns the pages of an answer that has one.
func answer(out engine.Object) []page { return []page{{out: out}} }

// fails returns the pages of a call that fails.
func fails(err error) []page { return []page{{err: err}} }

// scan runs a plan, and returns the resources, whether the listing was claimed to be whole, and
// the error that ended it.
func scan(t *testing.T, p *plan.Plan, s *service) (found []plugin.Resource, complete bool, err error) {
	t.Helper()

	return scanUnit(t, p, plugin.Unit{SubAccountId: account, RegionId: "us-east-1"}, s)
}

// scanUnit is scan for a scan unit of the test's own.
func scanUnit(t *testing.T, p *plan.Plan, unit plugin.Unit, s *service) (found []plugin.Resource, complete bool, err error) {
	t.Helper()

	return scanEnv(t, p, engine.Env{Unit: unit, Calls: s.call, Classify: classify})
}

// scanEnv is scan with an environment of the test's own.
func scanEnv(t *testing.T, p *plan.Plan, env engine.Env) (found []plugin.Resource, complete bool, err error) {
	t.Helper()

	for record, problem := range engine.Run(t.Context(), p, env) {
		if err != nil || complete {
			t.Fatalf("Run yielded %+v after its end", record)
		}
		switch one := record.(type) {
		case plugin.Resource:
			found = append(found, one)
		case plugin.Complete:
			complete = true
		default:
			err = problem
		}
	}
	return found, complete, err
}

// cages returns the plan of a cage with some reads.
func cages(reads ...plan.Call) *plan.Plan {
	return &plan.Plan{
		Type: "AWS::Zoo::Cage", ResourceId: plan.ResourceId{Rule: plan.Member, Path: "Arn"}, Reads: reads,
		List: plan.List{Call: plan.Call{Service: "zoo", Operation: "ListCages"}, Items: []string{"Cages"}},
	}
}

// read returns a read that is asked for a cage by its name.
func read(operation string, more map[string]plan.Binding) plan.Call {
	call := plan.Call{Service: "zoo", Operation: operation, Inputs: map[string]plan.Binding{"Name": {From: plan.FromItem, Path: "Name"}}}
	maps.Copy(call.Inputs, more)
	return call
}

func leo() engine.Object  { return engine.Object{"Arn": leoArn, "Name": "leo"} }
func maya() engine.Object { return engine.Object{"Arn": mayaArn, "Name": "maya"} }

func listed(items ...engine.Value) engine.Object { return engine.Object{"Cages": items} }

// properties decodes the properties of a resource.
func properties(t *testing.T, resource plugin.Resource) map[string]any {
	t.Helper()

	var got map[string]any
	if err := json.Unmarshal(resource.Properties, &got); err != nil {
		t.Fatalf("the properties are no JSON: %v", err)
	}
	return got
}

// TestList covers "Paging" and the complete claim in part 3 of "Provider plugin code structure"
// in the design.
func TestList(t *testing.T) {
	t.Parallel()

	nested := cages()
	nested.List.Items = []string{"Houses", "Cages"}
	named := cages()
	named.List.OnlyWith = "Name"
	notItself := cages()
	notItself.List.ParentWhere = map[string]string{"Name": "leo", "Arn": leoArn}
	noZoo := cages()
	noZoo.List.EmptyWhen = "NoSuchZoo"
	cases := []struct {
		name     string
		plan     *plan.Plan
		pages    []page
		want     []string
		complete bool
		err      error
	}{
		{name: "TwoPages", pages: []page{{out: listed(leo())}, {out: listed(maya())}}, want: []string{leoArn, mayaArn}, complete: true},
		{name: "AnEmptyFirstPage", pages: []page{{out: listed()}, {out: listed(maya())}}, want: []string{mayaArn}, complete: true},
		{name: "ThreePages", pages: []page{{out: listed(leo())}, {out: listed()}, {out: listed(maya())}}, want: []string{leoArn, mayaArn}, complete: true},
		{name: "None", pages: answer(listed()), complete: true},
		{name: "AListThatIsLeftOut", pages: answer(engine.Object{}), complete: true},
		{name: "AListInAList", plan: nested, pages: answer(engine.Object{"Houses": []engine.Value{listed(leo()), engine.Object{}, listed(maya())}}), want: []string{leoArn, mayaArn}, complete: true},
		{name: "WithoutTheParentItself", plan: notItself, pages: answer(listed(leo(), maya())), want: []string{mayaArn}, complete: true},
		{name: "AnErrorThatSaysNone", plan: noZoo, pages: fails(codedError("NoSuchZoo")), complete: true},
		{name: "AnotherErrorWithACode", plan: noZoo, pages: fails(codedError("NoSuchCage")), err: plugin.ErrUnavailable},
		{name: "AnErrorWithoutACode", pages: fails(codedError("")), err: plugin.ErrUnavailable},
		{name: "OnlyItemsWithAMember", plan: named, pages: answer(listed(engine.Object{"Arn": mayaArn}, leo())), want: []string{leoArn}, complete: true},
		{name: "NoItemWithTheMember", plan: named, pages: answer(listed(engine.Object{"Arn": mayaArn})), complete: true},
		{name: "AnErrorOnTheSecondPage", pages: []page{{out: listed(leo())}, {err: errOther}}, want: []string{leoArn}, err: plugin.ErrUnavailable},
		{name: "ADeniedList", pages: fails(errDenied), err: plugin.ErrAccessDenied},
		{name: "AListThatIsNone", pages: answer(engine.Object{"Cages": "leo"}), err: engine.ErrPlan},
		{name: "ItemsThatAreText", pages: answer(listed("leo")), err: engine.ErrPlan},
		{name: "AnItemWithoutAnArn", pages: answer(listed(engine.Object{"Name": "leo"})), err: engine.ErrPlan},
		{name: "AnArnThatIsNoText", pages: answer(listed(engine.Object{"Arn": true})), err: engine.ErrPlan},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			if one.plan == nil {
				one.plan = cages()
			}
			found, complete, err := scan(t, one.plan, &service{pages: map[string][]page{"ListCages": one.pages}})
			var got []string
			for _, resource := range found {
				got = append(got, resource.ResourceId)
			}
			if !slices.Equal(got, one.want) || complete != one.complete || !errors.Is(err, one.err) || (err == nil) != one.complete {
				t.Errorf("Run gave %q, complete %t and the error %v, want %q, %t and %v", got, complete, err, one.want, one.complete, one.err)
			}
		})
	}
}

// TestListInSets covers "a value of each set" among the bindings of part 2 of the same part of
// the design: the list call is made once for each set, and a null is not sent.
func TestListInSets(t *testing.T) {
	t.Parallel()

	p := cages()
	p.List.Inputs = map[string]plan.Binding{
		"Scope":    {From: plan.FromEachSet, Values: []jsontext.Value{jsontext.Value(`"Local"`), jsontext.Value(`"AWS"`)}},
		"Attached": {From: plan.FromEachSet, Values: []jsontext.Value{jsontext.Value(`null`), jsontext.Value(`true`)}},
	}
	s := &service{pages: map[string][]page{"ListCages Scope=Local": answer(listed(leo())), "ListCages Attached=true Scope=AWS": answer(listed(maya()))}}
	found, complete, err := scan(t, p, s)
	if len(found) != 2 || !complete || err != nil {
		t.Errorf("Run gave %d resources, complete %t and the error %v, want 2, true and none", len(found), complete, err)
	}
	p.List.Inputs["Scope"] = plan.Binding{From: plan.FromEachSet, Values: []jsontext.Value{jsontext.Value(`"Local`)}}
	if _, complete, err := scan(t, p, s); complete || !errors.Is(err, engine.ErrPlan) {
		t.Errorf("a value that is no JSON gave complete %t and the error %v, want engine.ErrPlan", complete, err)
	}
}

// TestReads covers "Reads of one resource" in part 3 of the same part of the design, and "The
// shape of Properties": what each read adds to the record.
func TestReads(t *testing.T) {
	t.Parallel()

	get, names := read("GetCage", nil), read("ListLocks", nil)
	lock := read("GetLock", map[string]plan.Binding{"Lock": {From: plan.FromRead, Operation: "ListLocks", Items: "Locks"}})
	byArn := plan.Call{Service: "zoo", Operation: "GetCage", Inputs: map[string]plan.Binding{"Arn": {From: plan.FromResourceId}}}
	noSize := read("GetCage", map[string]plan.Binding{"Size": {From: plan.FromItem, Path: "Size"}})
	fitting := read("GetCage", map[string]plan.Binding{"Name": {From: plan.FromItem, Path: "Name", Pattern: "|[a-z]{3}"}})
	short := read("GetCage", map[string]plan.Binding{"Name": {From: plan.FromItem, Path: "Name", Pattern: "|[a-z]{2}"}})
	lockById := read("GetLock", map[string]plan.Binding{"Lock": {From: plan.FromRead, Operation: "ListLocks", Items: "Locks", Path: "Id"}})
	inUnit := plan.Call{Service: "zoo", Operation: "GetCage", Inputs: map[string]plan.Binding{"Account": {From: plan.FromScanUnit, Path: "Account"}, "Region": {From: plan.FromScanUnit, Path: "Region"}}}
	unsaved := read("GetCage", nil)
	unsaved.NotSaved = []string{"Code.Link", "Doors[*].Key", "Notes"}
	onlyWith := func(member string) plan.Call {
		call := read("GetCage", nil)
		call.AskedOnlyWith = member
		return call
	}
	twoLocks := answer(engine.Object{"Locks": []engine.Value{"a", "b"}})
	denied := []plugin.Unread{{Operation: "GetCage", Code: "AccessDenied"}}
	cases := []struct {
		name   string
		reads  []plan.Call
		pages  map[string][]page
		want   map[string]any
		unread []plugin.Unread
	}{
		{name: "ByAMember", reads: []plan.Call{get}, pages: map[string][]page{"GetCage Name=leo": answer(engine.Object{"Size": int64(3)})}, want: map[string]any{"GetCage": map[string]any{"Size": 3.0}}},
		{name: "ByTheResourceId", reads: []plan.Call{byArn}, pages: map[string][]page{"GetCage Arn=" + leoArn: answer(engine.Object{"Size": "big"})}, want: map[string]any{"GetCage": map[string]any{"Size": "big"}}},
		{name: "OnTwoPages", reads: []plan.Call{names}, pages: map[string][]page{"ListLocks Name=leo": {{out: engine.Object{"Of": "leo", "Locks": []engine.Value{"a"}}}, {out: engine.Object{"Of": "leo", "Locks": []engine.Value{"b"}, "Keys": "1"}}}}, want: map[string]any{"ListLocks": map[string]any{"Of": "leo", "Keys": "1", "Locks": []any{"a", "b"}}}},
		{name: "OnThreePages", reads: []plan.Call{names}, pages: map[string][]page{"ListLocks Name=leo": {{out: engine.Object{"House": engine.Object{"Id": "h"}, "Locks": []engine.Value{"a"}}}, {out: engine.Object{"House": engine.Object{"Id": "h"}, "Locks": []engine.Value{"b"}}}, {out: engine.Object{"Locks": []engine.Value{"c"}}}}}, want: map[string]any{"ListLocks": map[string]any{"House": map[string]any{"Id": "h"}, "Locks": []any{"a", "b", "c"}}}},
		{name: "OnceForEachValue", reads: []plan.Call{names, lock}, pages: map[string][]page{"ListLocks Name=leo": twoLocks, "GetLock Lock=a Name=leo": answer(engine.Object{"Code": "1"}), "GetLock Lock=b Name=leo": answer(engine.Object{"Code": "2"})}, want: map[string]any{"ListLocks": map[string]any{"Locks": []any{"a", "b"}}, "GetLock": []any{map[string]any{"Code": "1"}, map[string]any{"Code": "2"}}}},
		{name: "OnceForAMemberOfEach", reads: []plan.Call{names, lockById}, pages: map[string][]page{"ListLocks Name=leo": answer(engine.Object{"Locks": []engine.Value{engine.Object{"Id": "a"}}}), "GetLock Lock=a Name=leo": answer(engine.Object{"Code": "1"})}, want: map[string]any{"ListLocks": map[string]any{"Locks": []any{map[string]any{"Id": "a"}}}, "GetLock": []any{map[string]any{"Code": "1"}}}},
		{name: "InTheScanUnit", reads: []plan.Call{inUnit}, pages: map[string][]page{"GetCage Account=" + account + " Region=us-east-1": answer(engine.Object{"Size": "big"})}, want: map[string]any{"GetCage": map[string]any{"Size": "big"}}},
		{name: "WithoutWhatIsNotSaved", reads: []plan.Call{unsaved}, pages: map[string][]page{"GetCage Name=leo": answer(engine.Object{"Code": engine.Object{"Link": "https", "Size": "big"}, "Doors": []engine.Value{engine.Object{"Key": "k", "Id": "d"}, engine.Object{"Id": "e"}}})}, want: map[string]any{"GetCage": map[string]any{"Code": map[string]any{"Size": "big"}, "Doors": []any{map[string]any{"Id": "d"}, map[string]any{"Id": "e"}}}}},
		{name: "WithTheMemberItIsAskedFor", reads: []plan.Call{onlyWith("Name")}, pages: map[string][]page{"GetCage Name=leo": answer(engine.Object{"Size": "big"})}, want: map[string]any{"GetCage": map[string]any{"Size": "big"}}},
		{name: "WithoutTheMemberItIsAskedFor", reads: []plan.Call{onlyWith("Lock")}, pages: map[string][]page{"GetCage Name=leo": fails(errDenied)}, want: map[string]any{}},
		{name: "ForNoValue", reads: []plan.Call{names, lock}, pages: map[string][]page{"ListLocks Name=leo": answer(engine.Object{}), "GetLock": nil}, want: map[string]any{"ListLocks": map[string]any{}, "GetLock": []any{}}},
		{name: "ForValuesThatAreNotKnown", reads: []plan.Call{names, lock}, pages: map[string][]page{"ListLocks Name=leo": fails(errDenied), "GetLock": nil}, want: map[string]any{}, unread: []plugin.Unread{{Operation: "ListLocks", Code: "AccessDenied"}}},
		{name: "DeniedForEachValue", reads: []plan.Call{names, lock}, pages: map[string][]page{"ListLocks Name=leo": twoLocks, "GetLock Lock=a Name=leo": fails(errDenied), "GetLock Lock=b Name=leo": fails(errDenied)}, want: map[string]any{"ListLocks": map[string]any{"Locks": []any{"a", "b"}}, "GetLock": []any{}}, unread: []plugin.Unread{{Operation: "GetLock", Code: "AccessDenied"}}},
		{name: "ByAMemberThatIsAbsent", reads: []plan.Call{noSize}, pages: map[string][]page{"GetCage": nil}, want: map[string]any{}},
		{name: "OfAValueThatFits", reads: []plan.Call{fitting}, pages: map[string][]page{"GetCage Name=leo": answer(engine.Object{"Size": "big"})}, want: map[string]any{"GetCage": map[string]any{"Size": "big"}}},
		{name: "OfAValueThatDoesNotFit", reads: []plan.Call{short}, pages: map[string][]page{"GetCage": nil}, want: map[string]any{}},
		{name: "Denied", reads: []plan.Call{get}, pages: map[string][]page{"GetCage Name=leo": fails(errDenied)}, want: map[string]any{}, unread: denied},
		{name: "DeniedOnTheSecondPage", reads: []plan.Call{get}, pages: map[string][]page{"GetCage Name=leo": {{out: engine.Object{"Size": "big"}}, {err: errDenied}}}, want: map[string]any{}, unread: denied},
		{name: "OfASettingThatIsNotThere", reads: []plan.Call{get, names}, pages: map[string][]page{"GetCage Name=leo": fails(errGone), "ListLocks Name=leo": twoLocks}, want: map[string]any{"ListLocks": map[string]any{"Locks": []any{"a", "b"}}}},
		{name: "OfOneThatIsGoneMeanwhile", reads: []plan.Call{names, get}, pages: map[string][]page{"GetCage Name=leo": fails(errGone), "ListLocks Name=leo": twoLocks}, want: map[string]any{"ListLocks": map[string]any{"Locks": []any{"a", "b"}}}, unread: []plugin.Unread{{Operation: "GetCage", Code: "NotFound"}}},
		{name: "OfAPartThatIsGone", reads: []plan.Call{names, lock, get}, pages: map[string][]page{"ListLocks Name=leo": twoLocks, "GetLock Lock=a Name=leo": fails(errGone), "GetLock Lock=b Name=leo": answer(engine.Object{"Code": "2"}), "GetCage Name=leo": answer(engine.Object{"Size": "big"})}, want: map[string]any{"ListLocks": map[string]any{"Locks": []any{"a", "b"}}, "GetLock": []any{map[string]any{"Code": "2"}}, "GetCage": map[string]any{"Size": "big"}}, unread: []plugin.Unread{{Operation: "GetLock", Code: "NotFound"}}},
		{name: "OfOneThatIsGone", reads: []plan.Call{get}, pages: map[string][]page{"GetCage Name=leo": fails(errGone)}, want: map[string]any{}, unread: []plugin.Unread{{Operation: "GetCage", Code: "NotFound"}}},
		{name: "OfWhatItDoesNotHave", reads: []plan.Call{get}, pages: map[string][]page{"GetCage Name=leo": fails(errNone)}, want: map[string]any{}},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			one.pages["ListCages"] = answer(listed(leo()))
			found, complete, err := scan(t, cages(one.reads...), &service{pages: one.pages})
			if len(found) != 1 || !complete || err != nil {
				t.Fatalf("Run gave %d resources, complete %t and the error %v, want 1, true and none", len(found), complete, err)
			}
			got := properties(t, found[0])
			if got["Arn"] != leoArn || got["Name"] != "leo" {
				t.Errorf("the properties are %v, want the members of the listed item among them", got)
			}
			delete(got, "Arn")
			delete(got, "Name")
			if !reflect.DeepEqual(got, one.want) || !slices.Equal(found[0].Unread, one.unread) {
				t.Errorf("the reads added %v, unread %v, want %v and %v", got, found[0].Unread, one.want, one.unread)
			}
		})
	}
}

// TestReadsThatEndTheUnit covers "Errors" in part 3 of the same part of the design: any other
// error of a read ends the stream, and there is no complete claim.
func TestReadsThatEndTheUnit(t *testing.T) {
	t.Parallel()

	get, names := read("GetCage", nil), read("ListLocks", nil)
	lock := read("GetLock", map[string]plan.Binding{"Lock": {From: plan.FromRead, Operation: "ListLocks", Items: "Locks"}})
	lockById := read("GetLock", map[string]plan.Binding{"Lock": {From: plan.FromRead, Operation: "ListLocks", Items: "Locks", Path: "Id"}})
	key := read("GetKey", map[string]plan.Binding{"Key": {From: plan.FromRead, Operation: "GetLock", Items: "Keys"}})
	oneLock := answer(engine.Object{"Locks": []engine.Value{"a"}})
	cases := []struct {
		name  string
		reads []plan.Call
		pages map[string][]page
		want  error
	}{
		{"AnotherError", []plan.Call{get}, map[string][]page{"GetCage Name=leo": fails(errOther)}, plugin.ErrUnavailable},
		{"NoStub", []plan.Call{get}, nil, engine.ErrPlan},
		{"ValuesThatAreNoList", []plan.Call{names, lock}, map[string][]page{"ListLocks Name=leo": answer(engine.Object{"Locks": "a"}), "GetLock": nil}, engine.ErrPlan},
		{"ValuesOfSeveralAnswers", []plan.Call{names, lock, key}, map[string][]page{"ListLocks Name=leo": oneLock, "GetLock Lock=a Name=leo": answer(engine.Object{"Keys": []engine.Value{"k"}}), "GetKey": nil}, engine.ErrPlan},
		{"AListThatChangesItsKind", []plan.Call{names}, map[string][]page{"ListLocks Name=leo": {{out: engine.Object{"Locks": "a"}}, {out: engine.Object{"Locks": []engine.Value{"b"}}}}}, engine.ErrPlan},
		{"PagesThatDiffer", []plan.Call{names}, map[string][]page{"ListLocks Name=leo": {{out: engine.Object{"House": engine.Object{"Id": "h"}}}, {out: engine.Object{"House": engine.Object{"Id": "i"}}}}}, engine.ErrPlan},
		{"APatternThatIsNone", []plan.Call{read("GetCage", map[string]plan.Binding{"Name": {From: plan.FromItem, Path: "Name", Pattern: "("}})}, map[string][]page{"GetCage": nil}, engine.ErrPlan},
		{"AMemberThatIsNotThere", []plan.Call{names, lockById}, map[string][]page{"ListLocks Name=leo": answer(engine.Object{"Locks": []engine.Value{engine.Object{"Name": "a"}}}), "GetLock": nil}, engine.ErrPlan},
		{"AMemberOfAText", []plan.Call{names, lockById}, map[string][]page{"ListLocks Name=leo": oneLock, "GetLock": nil}, engine.ErrPlan},
		{"AnUnknownPartOfTheUnit", []plan.Call{read("GetCage", map[string]plan.Binding{"Size": {From: plan.FromScanUnit, Path: "Size"}})}, map[string][]page{"GetCage": nil}, engine.ErrPlan},
		{"AnUnknownBinding", []plan.Call{read("GetCage", map[string]plan.Binding{"Size": {From: plan.FromCall}})}, map[string][]page{"GetCage": nil}, engine.ErrPlan},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			s := &service{pages: map[string][]page{"ListCages": answer(listed(leo(), maya()))}}
			maps.Copy(s.pages, one.pages)
			// An error of the plan reaches classify too, which does not know it.
			found, complete, err := scan(t, cages(one.reads...), s)
			if len(found) != 0 || complete || !errors.Is(err, one.want) {
				t.Errorf("Run gave %d resources, complete %t and the error %v, want none, false and %v", len(found), complete, err, one.want)
			}
		})
	}
}

// TestAReaderThatStops covers "yields a record as soon as its reads are done" in part 3 of the
// same part of the design: after the reader stops, no call is made.
func TestAReaderThatStops(t *testing.T) {
	t.Parallel()

	s := &service{pages: map[string][]page{"ListCages": {{out: listed(leo(), maya())}, {out: listed()}}, "GetCage Name=leo": answer(engine.Object{}), "GetCage Name=maya": answer(engine.Object{})}}
	env := engine.Env{Calls: s.call, Classify: classify}
	for _, err := range engine.Run(t.Context(), cages(read("GetCage", nil)), env) {
		if err != nil {
			t.Errorf("Run gave the error %v", err)
		}
		break
	}
	if want := []string{"ListCages", "GetCage Name=leo"}; !slices.Equal(s.asked, want) {
		t.Errorf("Run made the calls %q, want %q", s.asked, want)
	}
}

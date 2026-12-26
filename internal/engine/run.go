package engine

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/plan"
)

// ErrPlan is the error of a plan that the engine cannot carry out, and of an answer that is not
// what the plan says it is.
var ErrPlan = errors.New("the plan cannot be carried out")

// Outcome is what an error means for a call about one resource.
type Outcome int

const (
	// Fatal ends the scan unit.
	Fatal Outcome = iota

	// NotConfigured is that the resource has nothing of what the call reads. The answer is
	// left out of the record, and nothing is noted.
	NotConfigured

	// Denied is that the identity may not make the call.
	Denied

	// Gone is that the resource is there no longer.
	Gone
)

// Env is what a plan is run with.
type Env struct {
	// Unit is the scan unit.
	Unit plugin.Unit

	// Calls returns the stub of an operation, or nil where there is none.
	Calls func(service, operation string) Call

	// Classify returns what an error of a stub means for a call about one resource, and the
	// error of the contract that it is. The second is used where the first is [Fatal], and for
	// every error of a list call.
	Classify func(operation string, err error) (Outcome, error)
}

// Run lists the resources of a plan's type in one scan unit, and yields a record for each. It
// makes one call at a time. It yields a [plugin.Complete] last, and only when every list call
// returned its last page. An error is the last thing it yields.
func Run(ctx context.Context, p *plan.Plan, env Env) iter.Seq2[plugin.Record, error] {
	return func(yield func(plugin.Record, error) bool) {
		r := runner{plan: p, env: env}
		for record, err := range r.records(ctx) {
			if err != nil {
				yield(nil, fmt.Errorf("%s: %w", p.Type, err))
				return
			}
			if !yield(record, nil) {
				return
			}
		}
		yield(plugin.Complete{}, nil)
	}
}

// runner runs one plan in one scan unit.
type runner struct {
	plan *plan.Plan
	env  Env
}

// records yields the record of each listed resource, as soon as its reads are made.
func (r runner) records(ctx context.Context) iter.Seq2[plugin.Resource, error] {
	return func(yield func(plugin.Resource, error) bool) {
		for items, err := range r.listed(ctx) {
			if err != nil {
				yield(plugin.Resource{}, err)
				return
			}
			for _, item := range items {
				resource, err := r.resource(ctx, item)
				if !yield(resource, err) || err != nil {
					return
				}
			}
		}
	}
}

// listed yields the items of each page that the list calls return.
func (r runner) listed(ctx context.Context) iter.Seq2[[]Object, error] {
	return func(yield func([]Object, error) bool) {
		sets, err := listInputs(r.plan.List.Inputs)
		if err != nil {
			yield(nil, err)
			return
		}
		for _, inputs := range sets {
			for page, err := range r.pages(ctx, &r.plan.List.Call, inputs) {
				items, problem := r.itemsOf(page, err)
				if !yield(items, problem) || problem != nil {
					return
				}
			}
		}
	}
}

// itemsOf returns the listed items of a page that are of the plan's type, or the error of the
// contract for that of the call.
func (r runner) itemsOf(page Object, err error) ([]Object, error) {
	if err != nil {
		_, err = r.env.Classify(r.plan.List.Operation, err)
	}
	found := []Object{page}
	for _, name := range r.plan.List.Items {
		var inner []Object
		for i := 0; err == nil && i < len(found); i++ {
			inner, err = appendObjects(inner, found[i], name)
		}
		found = inner
	}
	if err != nil {
		return nil, fmt.Errorf("list with %s: %w", r.plan.List.Operation, err)
	}
	if with := r.plan.List.OnlyWith; with != "" {
		found = slices.DeleteFunc(found, func(item Object) bool { return item[with] == nil })
	}
	return found, nil
}

// pages yields the pages of one call's answer. An error of the stub is yielded as it is, and is
// the last thing it yields.
func (r runner) pages(ctx context.Context, call *plan.Call, inputs Object) iter.Seq2[Object, error] {
	return func(yield func(Object, error) bool) {
		stub := r.env.Calls(call.Service, call.Operation)
		if stub == nil {
			yield(nil, fmt.Errorf("%w: there is no stub for %s of the service %s", ErrPlan, call.Operation, call.Service))
			return
		}
		for token := ""; ; {
			page, next, err := stub(ctx, inputs, token)
			if err != nil {
				yield(nil, err)
				return
			}
			err = decodeDocuments(page, call.Documents)
			if !yield(page, err) || err != nil || next == "" {
				return
			}
			token = next
		}
	}
}

// listInputs returns the inputs of each list call that the bindings ask for.
func listInputs(bindings map[string]plan.Binding) ([]Object, error) {
	sets := []Object{{}}
	for _, name := range slices.Sorted(maps.Keys(bindings)) {
		values := bindings[name].Values
		if len(sets) < len(values) {
			sets = make([]Object, len(values))
		}
		for i, text := range values {
			if sets[i] == nil {
				sets[i] = Object{}
			}
			var value Value
			if err := json.Unmarshal(text, &value); err != nil {
				return nil, fmt.Errorf("%w: a value of the input %s: %w", ErrPlan, name, err)
			}
			if value != nil {
				sets[i][name] = value
			}
		}
	}
	return sets, nil
}

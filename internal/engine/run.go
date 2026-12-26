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
	// an error of a list call, unless its parent is gone or has nothing of the kind.
	Classify func(operation string, err error) (Outcome, error)

	// Parents returns the resources of a type that the earlier units of the same scope listed,
	// and whether they are all there are. It is asked only for a plan that has parents.
	Parents func(resourceType string) (listed []Listed, complete bool)

	// Keep is given each resource that the plan lists, for its children. It can be nil.
	Keep func(Listed)
}

// Run lists the resources of a plan's type in one scan unit, and yields a record for each. It
// makes one call at a time. It yields a [plugin.Complete] last, and only when every list call
// returned its last page, or said that there is nothing to list, or that the one parent or item
// that it is about is gone or has nothing of the kind, and the parents are all there are. An error is the last thing it yields.
func Run(ctx context.Context, p *plan.Plan, env Env) iter.Seq2[plugin.Record, error] {
	return func(yield func(plugin.Record, error) bool) {
		r := &runner{plan: p, env: env}
		for record, err := range r.records(ctx) {
			if err != nil {
				yield(nil, fmt.Errorf("%s: %w", p.Type, err))
				return
			}
			if !yield(record, nil) {
				return
			}
		}
		if !r.part {
			yield(plugin.Complete{}, nil)
		}
	}
}

// runner runs one plan in one scan unit.
type runner struct {
	plan *plan.Plan
	env  Env

	// part says that the resources are not all there are.
	part bool

	// named holds the ResourceId of each parent by its name, for a plan whose items name their
	// parent. It is nil for any other.
	named map[string]string

	// held is the first error about one parent or one item, and more the count of those after
	// it. The others are listed all the same, and the unit ends with the error.
	held error
	more int
}

// hold keeps an error for the end of the unit.
func (r *runner) hold(err error) {
	if r.held != nil {
		r.more++
		return
	}
	r.held = err
}

// heldError returns the error that was kept for the end of the unit, or nil.
func (r *runner) heldError() error {
	if r.more == 0 {
		return r.held
	}
	return fmt.Errorf("%w (and %d more parents or items had an error)", r.held, r.more)
}

// records yields the record of each listed resource, as soon as its reads are made.
func (r *runner) records(ctx context.Context) iter.Seq2[plugin.Resource, error] {
	return func(yield func(plugin.Resource, error) bool) {
		r.nameParents()
		places, err := r.places(ctx)
		for i := 0; err == nil && i < len(places); i++ {
			var more bool
			if more, err = r.recordsAt(ctx, places[i], yield); !more {
				return
			}
		}
		if err = errors.Join(err, r.heldError()); err != nil {
			yield(plugin.Resource{}, err)
		}
	}
}

// recordsAt yields the records of one list call. more is false where the reader has stopped.
func (r *runner) recordsAt(ctx context.Context, at place, yield func(plugin.Resource, error) bool) (more bool, err error) {
	for page, problem := range r.pages(ctx, &at.list.Call, at.inputs) {
		items, err := r.itemsOf(at, page, problem)
		if err != nil {
			return true, err
		}
		for _, item := range items {
			resource, err := r.resource(ctx, at, item)
			if errors.Is(err, ErrNoParent) {
				r.hold(err)
				continue
			}
			if err != nil {
				return true, err
			}
			r.keep(Listed{Id: resource.ResourceId, Item: item, Inputs: at.inputs})
			if !yield(resource, nil) {
				return false, nil
			}
		}
	}
	return true, nil
}

// keep hands a listed resource to who keeps it for its children.
func (r *runner) keep(one Listed) {
	if r.env.Keep != nil {
		r.env.Keep(one)
	}
}

// itemsOf returns the listed items of a page that are of the plan's type, or the error of the
// contract for that of the call. A parent that is gone since it was listed, or that has nothing
// of the kind, has no items. One whose items the identity may not list is an error for later.
func (r *runner) itemsOf(at place, page Object, err error) ([]Object, error) {
	if err != nil {
		if saysNone(at.list, err) {
			return nil, nil
		}
		var outcome Outcome
		outcome, err = r.env.Classify(at.list.Operation, err)
		err = fmt.Errorf("list with %s: %w", at.list.Operation, err)
		switch {
		case !at.ofOne || outcome == Fatal:
			return nil, err
		case outcome == Denied:
			r.hold(err)
		}
		return nil, nil
	}
	if len(at.list.Items) == 0 && holdsNothing(page) {
		// S3 answers so for a Multi-Region Access Point without a policy.
		return nil, nil
	}
	found := []Object{page}
	for _, name := range at.list.Items {
		var inner []Object
		for i := 0; err == nil && i < len(found); i++ {
			inner, err = appendObjects(inner, found[i], name)
		}
		found = inner
	}
	if err != nil {
		return nil, fmt.Errorf("list with %s: %w", at.list.Operation, err)
	}
	if with := at.list.OnlyWith; with != "" {
		found = slices.DeleteFunc(found, func(item Object) bool { return item[with] == nil })
	}
	if where := at.list.ParentWhere; len(where) > 0 {
		found = slices.DeleteFunc(found, func(item Object) bool { return isLike(item, where) })
	}
	return found, nil
}

// coded is an error that carries the code of AWS, as those of the SDK do.
type coded interface {
	error
	ErrorCode() string
}

// saysNone reports whether an error of the list call is the one with which AWS says that there
// is nothing to list.
func saysNone(list *plan.List, err error) bool {
	answered, is := errors.AsType[coded](err)
	return is && list.EmptyWhen != "" && answered.ErrorCode() == list.EmptyWhen
}

// isLike reports whether an item has each member of where, with that text.
func isLike(item Object, where map[string]string) bool {
	for name, text := range where {
		if item[name] != text {
			return false
		}
	}
	return true
}

// pages yields the pages of one call's answer. An error of the stub is yielded as it is, and is
// the last thing it yields.
func (r *runner) pages(ctx context.Context, call *plan.Call, inputs Object) iter.Seq2[Object, error] {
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
			err = errors.Join(removeAt(page, call.NotSaved), decodeDocuments(page, call.Documents))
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

package engine

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/plan"
)

// reading is one resource while its reads are made.
type reading struct {
	*runner
	place

	id       string
	parentId string
	item     Object
	read     Object // the answer of each read, by its operation
	unread   []plugin.Unread

	// absent are the reads that AWS found nothing for, since the last one that it answered.
	absent []string
}

// ask makes one read and keeps its answer. The answers of a read that is made once for each of
// several values are kept as a list. Nothing is kept where it is not known what to ask for,
// because an earlier read gave no answer, or the item lacks the value. Nor is it where the item
// lacks the member without which the plan does not ask.
func (r *reading) ask(ctx context.Context, call *plan.Call) error {
	if call.AskedOnlyWith != "" && r.item[call.AskedOnlyWith] == nil {
		return nil
	}
	sets, known, err := r.inputs(call)
	if err != nil || !known {
		return err
	}
	answers := []Value{}
	for _, inputs := range sets {
		if fits, err := matches(call.Inputs, inputs); err != nil {
			return err
		} else if !fits {
			continue
		}
		answer, has, err := r.answer(ctx, call, inputs)
		if err != nil {
			return err
		}
		if has {
			answers = append(answers, answer)
		}
	}
	if call.Repeats() {
		r.read[call.Operation] = answers
	} else if len(answers) > 0 {
		r.read[call.Operation] = answers[0]
	}
	return nil
}

// answer makes one call to its last page. has is false where the resource has nothing of the
// kind, and where it could not be read, which it notes.
func (r *reading) answer(ctx context.Context, call *plan.Call, inputs Object) (whole Object, has bool, err error) {
	whole = Object{}
	for page, problem := range r.pages(ctx, call, inputs) {
		if problem == nil {
			problem = join(whole, page)
		}
		if problem == nil {
			continue
		}
		outcome, err := r.env.Classify(call.Operation, problem)
		switch outcome {
		case NotConfigured:
		case Denied:
			r.note(call.Operation, "AccessDenied")
		case Gone:
			if call.Repeats() {
				r.note(call.Operation, "NotFound")
				break
			}
			r.absent = append(r.absent, call.Operation)
		case Fatal:
			return nil, false, fmt.Errorf("read with %s: %w", call.Operation, err)
		}
		return nil, false, nil
	}
	// The resource is there, so what AWS did not find before is a setting that it does not have.
	r.absent = nil
	return whole, true, nil
}

// note notes a call that could not read the resource, once for each reason.
func (r *reading) note(operation, code string) {
	unread := plugin.Unread{Operation: operation, Code: code}
	if !slices.Contains(r.unread, unread) {
		r.unread = append(r.unread, unread)
	}
}

// join adds the next page of an answer to the pages before it: the elements of its lists come
// after theirs. Any other member has to be the same on each page that has it, because the engine
// cannot tell which of two values is the right one.
func join(whole, page Object) error {
	for name, value := range page {
		before, has := whole[name]
		if !has {
			whole[name] = value
			continue
		}
		first, isList := before.([]Value)
		more, isMore := value.([]Value)
		switch {
		case isList && isMore:
			whole[name] = slices.Concat(first, more)
		case !reflect.DeepEqual(before, value):
			return fmt.Errorf("%w: two pages of one answer differ in %s", ErrPlan, name)
		}
	}
	return nil
}

// inputs returns the inputs of each call that a read makes. known is false where a value to ask
// with is not known.
func (r *reading) inputs(call *plan.Call) (sets []Object, known bool, err error) {
	sets = []Object{{}}
	for _, name := range slices.Sorted(maps.Keys(call.Inputs)) {
		values, isKnown, problem := r.valuesOf(call.Inputs[name])
		if problem != nil || !isKnown {
			return nil, false, problem
		}
		var longer []Object
		for _, set := range sets {
			for _, value := range values {
				with := maps.Clone(set)
				with[name] = value
				longer = append(longer, with)
			}
		}
		sets = longer
	}
	return sets, true, nil
}

// valuesOf returns the values that an input takes in turn. known is false where the item lacks
// the value, and where the read that gives the values has no answer.
func (r *reading) valuesOf(binding plan.Binding) (values []Value, known bool, err error) {
	switch binding.From {
	case plan.FromResourceId:
		return []Value{r.id}, true, nil
	case plan.FromItem:
		value, has := r.item[binding.Path]
		return []Value{value}, has, nil
	case plan.FromRead:
		answer, has := r.read[binding.Operation]
		if !has {
			return nil, false, nil
		}
		object, isObject := answer.(Object)
		if !isObject {
			return nil, false, fmt.Errorf("%w: the read %s has several answers, and another takes its values from one", ErrPlan, binding.Operation)
		}
		values, err = membersAt(object, binding.Items, binding.Path)
		return values, err == nil, err
	case plan.FromScanUnit:
		value, has := r.fromUnit(binding)
		if !has {
			err = fmt.Errorf("%w: the scan unit has no %s", ErrPlan, binding.Path)
		}
		return []Value{value}, has, err
	case plan.FromParent:
		value, has := r.fromParent(binding)
		return []Value{value}, has, nil
	case plan.FromCall:
		value, has := r.fromCall(binding)
		if !has {
			err = fmt.Errorf("%w: the list call takes no %s of an earlier call", ErrPlan, binding.Path)
		}
		return []Value{value}, has, err
	case plan.FromEachValue:
		for at := 0; err == nil && at < len(binding.Values); at++ {
			var value Value
			value, err = planned(binding.Path, binding, at)
			values = append(values, value)
		}
		return values, err == nil, err
	case plan.FromParents, plan.FromValue, plan.FromEachSet:
	}
	return nil, false, fmt.Errorf("%w: a read takes a value from %s", ErrPlan, binding.From)
}

// matches reports whether each input that is text matches its pattern, if it has one, as a
// whole. AWS refuses a call with any other value.
func matches(bindings map[string]plan.Binding, inputs Object) (bool, error) {
	for name, binding := range bindings {
		text, isText := inputs[name].(string)
		if binding.Pattern == "" || !isText {
			continue
		}
		pattern, err := regexp.Compile(`^(?:` + binding.Pattern + `)$`)
		if err != nil {
			return false, fmt.Errorf("%w: the pattern of the input %s: %w", ErrPlan, name, err)
		}
		if !pattern.MatchString(text) {
			return false, nil
		}
	}
	return true, nil
}

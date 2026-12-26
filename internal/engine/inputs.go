package engine

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
)

// ErrInput is the error of a call whose inputs the stub cannot send: the plan and the stub do
// not fit each other, which is a fault of the generator.
var ErrInput = errors.New("the stub cannot send the input")

// Inputs gives a stub the inputs of a call, each as the kind that its request has. A stub
// asks for every input that a plan can fill, and then for [Inputs.Err].
type Inputs struct {
	given Object
	asked []string
	errs  []error
}

// ReadInputs returns the inputs of a call.
func ReadInputs(given Object) *Inputs { return &Inputs{given: given} }

// Text returns an input that is text, or nil where the call has none of that name.
func (in *Inputs) Text(name string) *string { return input[string](in, name) }

// Whole returns an input that is a whole number, or nil where the call has none of that name.
func (in *Inputs) Whole(name string) *int64 { return input[int64](in, name) }

// Int32 returns an input that is a whole number, for a request that takes a short one, or nil
// where the call has none of that name.
func (in *Inputs) Int32(name string) *int32 {
	value := input[int64](in, name)
	if value == nil {
		return nil
	}
	if *value != int64(int32(*value)) { //nolint:gosec // the comparison finds a number that is too large
		in.errs = append(in.errs, fmt.Errorf("%w %s: %d is too large for it", ErrInput, name, *value))
		return nil
	}
	short := int32(*value) //nolint:gosec // checked above
	return &short
}

// Int32OrZero is [Inputs.Int32] for a request that leaves zero out, so zero and no value are the
// same call.
func (in *Inputs) Int32OrZero(name string) int32 {
	value := in.Int32(name)
	if value == nil {
		return 0
	}
	return *value
}

// Texts returns an input that is a list of texts, or nil where the call has none of that name.
func (in *Inputs) Texts(name string) []string { return Structures[string](in, name) }

// Structures returns an input that is a list whose elements are of one kind of the SDK, or nil
// where the call has none of that name. The SDK's members have the names of the plan's.
func Structures[T any](in *Inputs, name string) []T {
	given := input[[]Value](in, name)
	if given == nil {
		return nil
	}
	text, err := json.Marshal(*given)
	var values []T
	if err == nil {
		err = json.Unmarshal(text, &values, json.RejectUnknownMembers(true))
	}
	if err != nil {
		in.errs = append(in.errs, fmt.Errorf("%w %s: %w", ErrInput, name, err))
	}
	return values
}

// Bool returns an input that is a truth value, or false where the call has none of that name.
// The SDK's requests leave false out, so false and no value are the same call.
func (in *Inputs) Bool(name string) bool {
	value := input[bool](in, name)
	return value != nil && *value
}

// EnumInput returns an input that is a value of an enumeration, or empty text, which the SDK
// does not send, where the call has none of that name.
func EnumInput[T ~string](in *Inputs, name string) T {
	value := input[string](in, name)
	if value == nil {
		return ""
	}
	return T(*value)
}

// Err returns the error of an input of another kind than the request takes, and of one that
// the stub did not ask for.
func (in *Inputs) Err() error {
	for name := range in.given {
		if !slices.Contains(in.asked, name) {
			in.errs = append(in.errs, fmt.Errorf("%w %s: it does not know that input", ErrInput, name))
		}
	}
	return errors.Join(in.errs...)
}

// input returns an input of the kind T, or nil where the call has none of that name.
func input[T any](in *Inputs, name string) *T {
	in.asked = append(in.asked, name)
	given, has := in.given[name]
	if !has {
		return nil
	}
	value, fits := given.(T)
	if !fits {
		in.errs = append(in.errs, fmt.Errorf("%w %s: the plan gives a value of the kind %T, and the request takes a %T", ErrInput, name, given, value))
		return nil
	}
	return &value
}

// Package engine lists and reads AWS resources by their plans. It knows resources and
// nothing about AWS's SDK for Go: the generated stubs make the calls, and hand it each
// answer as a tree of values.
package engine

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"time"
)

// ErrCutShort is the error of an answer that says that it is not whole and does not say how to
// ask for the rest. What it lacks would be missing from a scan that calls itself complete.
var ErrCutShort = errors.New("AWS says that there is more and gives no token for it")

// Value is an API answer, or a part of one, as a tree: an [Object], a []Value, a string, a
// bool, an int64 or a float64. Members have the names of the API model. A member that AWS
// left out is not in the tree, so a Value inside an Object or a list is never nil.
type Value = any

// Object is a structure or a map of an API answer.
type Object = map[string]Value

// Call is a generated stub for one API operation. It makes one request and returns one page
// of the answer. token is the next of the page before, and empty for the first page; next is
// empty on the last page. An error of the SDK is returned as it is.
type Call func(ctx context.Context, in Object, token string) (out Object, next string, err error)

// A writer turns a value of the SDK into a [Value]. The functions below, down to Map, are
// writers or make one, and the generated code has one for each structure.

// Text writes text, or a value of an enumeration of text.
func Text[T ~string](value *T) Value { return string(*value) }

// Bool writes a truth value.
func Bool(value *bool) Value { return *value }

// Integer writes a whole number.
func Integer[T ~int32 | ~int64](value *T) Value { return int64(*value) }

// Decimal writes a number that need not be whole.
func Decimal(value *float64) Value { return *value }

// Time writes a time as RFC 3339 text in UTC.
func Time(value *time.Time) Value { return value.UTC().Format(time.RFC3339Nano) }

// Bytes writes binary data as base64 text.
func Bytes(value *[]byte) Value { return base64.StdEncoding.EncodeToString(*value) }

// List returns the writer of a list whose elements are written by write.
func List[T any](write func(*T) Value) func(*[]T) Value {
	return func(values *[]T) Value {
		written := make([]Value, 0, len(*values))
		for i := range *values {
			written = append(written, write(&(*values)[i]))
		}
		return written
	}
}

// Map returns the writer of a map whose values are written by write.
func Map[K ~string, T any](write func(*T) Value) func(*map[K]T) Value {
	return func(values *map[K]T) Value {
		written := make(Object, len(*values))
		for key, value := range *values {
			written[string(key)] = write(&value)
		}
		return written
	}
}

// Put adds a member to an object, unless AWS left it out.
func Put[T any](to Object, name string, value *T, write func(*T) Value) {
	if value != nil {
		to[name] = write(value)
	}
}

// PutScalar adds a number or a truth value to an object, unless AWS left it out. The SDK has a
// pointer for some of them and a plain value for others, and its API model does not say which.
// A plain value cannot say that AWS left the member out, so it is always added.
func PutScalar(to Object, name string, value any) {
	switch given := value.(type) {
	case *bool:
		Put(to, name, given, Bool)
	case *int32:
		Put(to, name, given, Integer)
	case *int64:
		Put(to, name, given, Integer)
	case *float64:
		Put(to, name, given, Decimal)
	case bool:
		to[name] = given
	case int32:
		to[name] = int64(given)
	case int64:
		to[name] = given
	case float64:
		to[name] = given
	default:
		panic(fmt.Sprintf("the generated code writes the member %s of the type %T as a number or a truth value", name, value))
	}
}

// PutEnum adds a value of an enumeration to an object, unless AWS left it out. The SDK gives
// empty text for one that is left out.
func PutEnum[T ~string](to Object, name string, value T) {
	if value != "" {
		to[name] = string(value)
	}
}

// PutList adds a list to an object, unless AWS left it out. The SDK gives a nil list for one
// that is left out, and an empty one for a list with no element.
func PutList[T any](to Object, name string, values []T, write func(*T) Value) {
	if values != nil {
		to[name] = List(write)(&values)
	}
}

// PutMap adds a map to an object, unless AWS left it out, as [PutList] does a list.
func PutMap[K ~string, T any](to Object, name string, values map[K]T, write func(*T) Value) {
	if values != nil {
		to[name] = Map[K](write)(&values)
	}
}

// PutBytes adds binary data to an object, unless AWS left it out.
func PutBytes(to Object, name string, value []byte) {
	if value != nil {
		to[name] = Bytes(&value)
	}
}

// Token returns the token of a page as a request takes it: nil for the first page.
func Token(token string) *string {
	if token == "" {
		return nil
	}
	return &token
}

// NextPage returns the token of the next page in an answer, which is empty on the last page.
// cut is the answer's member that says that there is more: a truth value, a pointer to one, or
// nil where the answer has no such member. NextPage gives [ErrCutShort] for an answer that says
// so and has no token.
func NextPage(token *string, cut any) (string, error) {
	if token != nil && *token != "" {
		return *token, nil
	}
	more, isBool := cut.(bool)
	if pointer, is := cut.(*bool); is && pointer != nil {
		more, isBool = *pointer, true
	}
	if isBool && more {
		return "", ErrCutShort
	}
	return "", nil
}

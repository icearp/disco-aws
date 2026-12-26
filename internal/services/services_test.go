package services_test

import (
	"context"
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/lambdacore"
	coretypes "github.com/aws/aws-sdk-go-v2/service/lambdacore/types"
	"github.com/aws/aws-sdk-go-v2/service/lambdamicrovms"
	"github.com/aws/aws-sdk-go-v2/service/lambdaweb"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/s3control"
	"github.com/aws/smithy-go/middleware"

	"github.com/icearp/disco-aws/internal/engine"
	"github.com/icearp/disco-aws/internal/plan"
	"github.com/icearp/disco-aws/internal/services"
)

// The tests of this file run every generated stub with made-up answers. No request leaves the
// SDK's client: a step of its own takes the request and gives the answer. The types of the
// SDK say what a member is, so a test does not repeat what the generator read in the model.

// clients returns a client of the SDK for each service. It is the one thing here that a new
// service needs.
func clients() map[string]any {
	return map[string]any{"ec2": ec2.NewFromConfig(aws.Config{}), "iam": iam.NewFromConfig(aws.Config{}), "kms": kms.NewFromConfig(aws.Config{}), "lambda": lambda.NewFromConfig(aws.Config{}), "lambdacore": lambdacore.NewFromConfig(aws.Config{}), "lambdamicrovms": lambdamicrovms.NewFromConfig(aws.Config{}), "lambdaweb": lambdaweb.NewFromConfig(aws.Config{}), "rds": rds.NewFromConfig(aws.Config{}), "s3": s3.NewFromConfig(aws.Config{}), "s3control": s3control.NewFromConfig(aws.Config{})}
}

// stub is a generated stub with what a test needs to run it.
type stub struct {
	service services.Service
	name    string

	// inputs are the inputs that some plan fills.
	inputs map[string]bool

	// answer is the type of the SDK's answer.
	answer reflect.Type
}

// stubs returns every stub, and fails the test where the stubs of a service are not the calls
// that the plans make.
func stubs(t *testing.T) []stub {
	t.Helper()

	planned := map[string]map[string]map[string]bool{}
	for _, service := range services.All() {
		for _, one := range plansOf(t, service) {
			for _, call := range one.Calls() {
				if planned[call.Service] == nil {
					planned[call.Service] = map[string]map[string]bool{}
				}
				if planned[call.Service][call.Operation] == nil {
					planned[call.Service][call.Operation] = map[string]bool{}
				}
				for name := range call.Inputs {
					planned[call.Service][call.Operation][name] = true
				}
			}
		}
	}
	var all []stub
	for _, service := range services.All() {
		names := slices.Sorted(maps.Keys(service.Calls(aws.Config{})))
		if want := slices.Sorted(maps.Keys(planned[service.Name])); !slices.Equal(names, want) {
			t.Fatalf("%s has the stubs %q, want %q, which the plans call", service.Name, names, want)
		}
		client := clients()[service.Name]
		if client == nil {
			t.Fatalf("the function clients has no client for %s", service.Name)
		}
		for _, name := range names {
			answer := reflect.ValueOf(client).MethodByName(name).Type().Out(0).Elem()
			all = append(all, stub{service: service, name: name, inputs: planned[service.Name][name], answer: answer})
		}
	}
	return all
}

// plansOf returns the plans of a service.
func plansOf(t *testing.T, service services.Service) []plan.Plan {
	t.Helper()

	var plans []plan.Plan
	if err := json.Unmarshal(service.Plans, &plans, json.RejectUnknownMembers(true)); err != nil || len(plans) == 0 {
		t.Fatalf("%s has %d plans that can be read, and the error %v", service.Name, len(plans), err)
	}
	return plans
}

// run calls the stub with an answer, and returns what the stub made of it and the request that
// it sent. It fails the test for an error.
func (s stub) run(t *testing.T, given engine.Object, token string, answer any) (engine.Object, string, reflect.Value) {
	t.Helper()

	out, next, request, err := s.call(t, given, token, answer)
	if err != nil {
		t.Fatalf("the stub gave the error %v", err)
	}
	return out, next, request
}

// call is run with the stub's error.
func (s stub) call(t *testing.T, given engine.Object, token string, answer any) (engine.Object, string, reflect.Value, error) {
	t.Helper()

	var request reflect.Value
	take := middleware.InitializeMiddlewareFunc("made-up answer", func(_ context.Context, in middleware.InitializeInput, _ middleware.InitializeHandler) (middleware.InitializeOutput, middleware.Metadata, error) {
		request = reflect.ValueOf(in.Parameters).Elem()
		return middleware.InitializeOutput{Result: answer}, middleware.Metadata{}, nil
	})
	config := aws.Config{APIOptions: []func(*middleware.Stack) error{func(stack *middleware.Stack) error {
		return stack.Initialize.Add(take, middleware.Before)
	}}}
	out, next, err := s.service.Calls(config)[s.name](t.Context(), given, token)
	return out, next, request, err
}

// TestAnswers covers "Writer tests" in part 7 of "Provider plugin code structure" in the
// design: every member of an answer is in the value tree, under the name and with the value
// that it has, but for what is about the page.
func TestAnswers(t *testing.T) {
	t.Parallel()

	for _, one := range stubs(t) {
		t.Run(one.service.Name+"/"+one.name, func(t *testing.T) {
			t.Parallel()

			answer, filler := reflect.New(one.answer), 0
			fill(t, answer.Elem(), &filler)
			out, next, _ := one.run(t, engine.Object{}, "", answer.Interface())
			token := tokenField(answer.Elem(), next)
			if hasToken(one.answer) != (token != "") {
				t.Errorf("the stub gives the next token %q, and it is in the member %q of the answer", next, token)
			}
			compare(t, one.name, out, answer.Elem(), pageFields(one.answer)...)
		})
	}
}

// TestAnswersThatAreCutShort covers "no response said it was partial" in the design: an answer
// that says that there is more, and gives no token for it, is an error.
func TestAnswersThatAreCutShort(t *testing.T) {
	t.Parallel()

	for _, one := range stubs(t) {
		more := moreField(one.answer)
		if more == "" {
			continue
		}
		t.Run(one.service.Name+"/"+one.name, func(t *testing.T) {
			t.Parallel()

			answer := reflect.New(one.answer)
			says := answer.Elem().FieldByName(more)
			if says.Kind() == reflect.Pointer {
				says.Set(reflect.New(says.Type().Elem()))
				says = says.Elem()
			}
			says.SetBool(true)
			if _, _, _, err := one.call(t, engine.Object{}, "", answer.Interface()); !errors.Is(err, engine.ErrCutShort) {
				t.Errorf("the stub gave the error %v, want engine.ErrCutShort", err)
			}
		})
	}
}

// hasToken reports whether an answer can be one of several pages, by the names of its members.
func hasToken(answer reflect.Type) bool {
	return len(pageFields(answer)) > 0
}

// pageFields returns the names of the members of an answer that are about the page: the token of
// the next one, the token that the page was asked with, and whether there is more.
func pageFields(answer reflect.Type) []string {
	return slices.DeleteFunc([]string{"NextToken", "Marker", "NextMarker", "ContinuationToken", "NextContinuationToken", "IsTruncated", "Truncated"}, func(name string) bool {
		_, has := answer.FieldByName(name)
		return !has
	})
}

// moreField returns the name of the member of an answer that says that there is more, and empty
// text for no such member.
func moreField(answer reflect.Type) string {
	for _, name := range []string{"IsTruncated", "Truncated"} {
		if _, has := answer.FieldByName(name); has {
			return name
		}
	}
	return ""
}

// tokenField returns the name of the member of an answer that holds the token of the next
// page, and empty text for no token.
func tokenField(answer reflect.Value, next string) string {
	for field, value := range answer.Fields() {
		if !field.IsExported() || next == "" {
			continue
		}
		if text, is := reflect.TypeAssert[*string](value); is && *text == next {
			return field.Name
		}
	}
	return ""
}

// TestAnswersWithNothing covers "A nil member is left out" in part 3 of the same part of the
// design: a member that AWS left out is not in the tree. A plain number or truth value of the
// SDK cannot say so, and stands as it is.
func TestAnswersWithNothing(t *testing.T) {
	t.Parallel()

	for _, one := range stubs(t) {
		t.Run(one.service.Name+"/"+one.name, func(t *testing.T) {
			t.Parallel()

			answer := reflect.New(one.answer)
			out, next, _ := one.run(t, engine.Object{}, "", answer.Interface())
			if next != "" {
				t.Errorf("an answer with nothing gives the next token %q", next)
			}
			for name, value := range out {
				kind := answer.Elem().FieldByName(exported(name)).Kind()
				if kind == reflect.String || kind == reflect.Pointer || kind == reflect.Slice || kind == reflect.Map {
					t.Errorf("an answer with nothing gives %s the value %v, want no such member", name, value)
				}
			}
		})
	}
}

// TestRequests covers "A stub sets only the inputs a plan fills" in part 3 of the same part of
// the design, and "One API request": each input is in the request, and nothing else but the
// token of the page.
func TestRequests(t *testing.T) {
	t.Parallel()

	for _, one := range stubs(t) {
		t.Run(one.service.Name+"/"+one.name, func(t *testing.T) {
			t.Parallel()

			answer := reflect.New(one.answer).Interface()
			_, _, empty := one.run(t, engine.Object{}, "", answer)
			given := engine.Object{}
			for name := range one.inputs {
				given[name] = "the " + name
				switch empty.FieldByName(exported(name)).Type() {
				case reflect.TypeFor[bool]():
					given[name] = true
				case reflect.TypeFor[*int64](), reflect.TypeFor[*int32](), reflect.TypeFor[int32]():
					given[name] = int64(7)
				case reflect.TypeFor[[]string]():
					given[name] = []engine.Value{"the " + name}
				case reflect.TypeFor[[]ec2types.Filter]():
					given[name] = []engine.Value{engine.Object{"Name": "the " + name}}
				}
			}
			_, _, request := one.run(t, given, "the page", answer)
			want := maps.Clone(given)
			if hasToken(one.answer) {
				want["the token"] = "the page"
			}
			got := []string{}
			for field, value := range request.Fields() {
				if field.Type == reflect.TypeFor[[]ec2types.Filter]() && value.Len() == 1 {
					filters, _ := reflect.TypeAssert[[]ec2types.Filter](value)
					value = reflect.ValueOf([]engine.Object{{"Name": aws.ToString(filters[0].Name)}})
				}
				if field.IsExported() && !value.IsZero() {
					got = append(got, fmt.Sprint(reflect.Indirect(value)))
				}
				if input := valueOf(given, field.Name); input != nil && fmt.Sprint(reflect.Indirect(value)) != fmt.Sprint(input) {
					t.Errorf("the request has %s as %v, want %v", field.Name, value, input)
				}
			}
			slices.Sort(got)
			if values := texts(want); !slices.Equal(got, values) {
				t.Errorf("the request holds %q, want %q", got, values)
			}
		})
	}
}

// texts returns the values of an object as text, in order.
func texts(object engine.Object) []string {
	values := make([]string, 0, len(object))
	for _, value := range object {
		values = append(values, fmt.Sprint(value))
	}
	slices.Sort(values)
	return values
}

// valueOf returns the member of an object that the SDK has under a name, or nil.
func valueOf(object engine.Object, name string) engine.Value {
	for key, value := range object {
		if exported(key) == name {
			return value
		}
	}
	return nil
}

// exported returns the name that the SDK gives to a member of the API model.
func exported(name string) string { return strings.ToUpper(name[:1]) + name[1:] }

// unions returns one of the kinds of each union that an answer holds, by the interface that the
// SDK has for it. Go cannot list the types of an interface.
func unions() map[reflect.Type]any {
	return map[reflect.Type]any{
		reflect.TypeFor[coretypes.NetworkConnectorConfiguration](): &coretypes.NetworkConnectorConfigurationMemberVpcEgressConfiguration{},
		reflect.TypeFor[s3types.AnalyticsFilter]():                 &s3types.AnalyticsFilterMemberAnd{},
		reflect.TypeFor[s3types.MetricsFilter]():                   &s3types.MetricsFilterMemberTag{},
	}
}

// fill puts a value of its own in every member of an answer. A number that counts up makes
// each value differ from the others.
func fill(t *testing.T, to reflect.Value, count *int) {
	t.Helper()

	*count++
	if at, is := reflect.TypeAssert[*time.Time](to.Addr()); is {
		*at = time.Date(2026, 1, 2, 3, 4, 5, *count, time.FixedZone("made up", 3600))
		return
	}
	switch to.Kind() { //nolint:exhaustive // the default fails the test for any other kind
	case reflect.Pointer:
		to.Set(reflect.New(to.Type().Elem()))
		fill(t, to.Elem(), count)
	case reflect.String:
		to.SetString(fmt.Sprintf("text %d", *count))
	case reflect.Bool:
		to.SetBool(true)
	case reflect.Int32, reflect.Int64:
		to.SetInt(int64(*count))
	case reflect.Float64:
		to.SetFloat(float64(*count) + 0.5)
	case reflect.Uint8:
		to.SetUint(7)
	case reflect.Slice:
		to.Set(reflect.MakeSlice(to.Type(), 2, 2))
		fill(t, to.Index(0), count)
		fill(t, to.Index(1), count)
	case reflect.Map:
		key, value := reflect.New(to.Type().Key()).Elem(), reflect.New(to.Type().Elem()).Elem()
		fill(t, key, count)
		fill(t, value, count)
		to.Set(reflect.MakeMap(to.Type()))
		to.SetMapIndex(key, value)
	case reflect.Struct:
		for field, value := range to.Fields() {
			if field.IsExported() && field.Name != "ResultMetadata" {
				fill(t, value, count)
			}
		}
	case reflect.Interface:
		one, has := unions()[to.Type()]
		if !has {
			t.Fatalf("the answer holds a %s, which the test cannot fill: add one of its kinds to unions", to.Type())
		}
		to.Set(reflect.ValueOf(one))
		fill(t, to.Elem().Elem(), count)
	default:
		t.Fatalf("the answer holds a %s, which the test cannot fill", to.Type())
	}
}

// compare fails the test where a value of the tree is not what the SDK's value is. It leaves
// some members out, which the tree must not have.
func compare(t *testing.T, path string, got engine.Value, want reflect.Value, leftOut ...string) {
	t.Helper()

	if want.Kind() == reflect.Interface {
		_, member, _ := strings.Cut(want.Elem().Elem().Type().Name(), "Member")
		object, is := got.(engine.Object)
		if !is || len(object) != 1 {
			t.Errorf("%s is %v, want the one member %s", path, got, member)
			return
		}
		compare(t, path+"."+member, object[member], want.Elem().Elem().FieldByName("Value"))
		return
	}
	want = reflect.Indirect(want)
	if want.Kind() == reflect.Struct && want.Type() != reflect.TypeFor[time.Time]() {
		compareMembers(t, path, got, want, leftOut...)
		return
	}
	switch value := want.Interface().(type) {
	case time.Time:
		equal(t, path, got, value.UTC().Format(time.RFC3339Nano))
		return
	case []byte:
		equal(t, path, got, base64.StdEncoding.EncodeToString(value))
		return
	}
	switch want.Kind() { //nolint:exhaustive // the default compares any other kind as it is
	case reflect.Slice:
		list, is := got.([]engine.Value)
		if !is || len(list) != want.Len() {
			t.Errorf("%s is %v, want a list of %d", path, got, want.Len())
			return
		}
		for i, element := range list {
			compare(t, fmt.Sprintf("%s[%d]", path, i), element, want.Index(i))
		}
	case reflect.Map:
		object, is := got.(engine.Object)
		if !is || len(object) != want.Len() {
			t.Errorf("%s is %v, want a map of %d", path, got, want.Len())
			return
		}
		for key, value := range want.Seq2() {
			compare(t, path+"."+key.String(), object[key.String()], value)
		}
	case reflect.Int32, reflect.Int64:
		equal(t, path, got, want.Int())
	case reflect.String:
		equal(t, path, got, want.String())
	default:
		equal(t, path, got, want.Interface())
	}
}

// compareMembers compares the members of a structure.
func compareMembers(t *testing.T, path string, got engine.Value, want reflect.Value, leftOut ...string) {
	t.Helper()

	object, is := got.(engine.Object)
	if !is {
		t.Errorf("%s is %v, want an object", path, got)
		return
	}
	members := 0
	for field, value := range want.Fields() {
		if !field.IsExported() || field.Name == "ResultMetadata" || slices.Contains(leftOut, field.Name) {
			continue
		}
		members++
		compare(t, path+"."+field.Name, valueOf(object, field.Name), value)
	}
	if len(object) != members {
		t.Errorf("%s has the members %q, want %d of them", path, slices.Sorted(maps.Keys(object)), members)
	}
}

// equal fails the test where a value of the tree is not the wanted one, of the wanted kind.
func equal(t *testing.T, path string, got, want engine.Value) {
	t.Helper()

	if got != want {
		t.Errorf("%s is %v (%T), want %v (%T)", path, got, got, want, want)
	}
}

// TestCatalog covers "The catalog comes from the plans" in part 2 of the same part of the
// design: each plan has one entry of its own name, and each entry a plan.
func TestCatalog(t *testing.T) {
	t.Parallel()

	var planned, listed []string
	for _, service := range services.All() {
		for _, one := range plansOf(t, service) {
			planned = append(planned, service.Name+" "+one.Type)
		}
	}
	for _, entry := range services.Catalog() {
		listed = append(listed, entry.ApiService+" "+strings.Join(entry.ResourceTypes, " "))
	}
	slices.Sort(planned)
	slices.Sort(listed)
	if !slices.Equal(listed, planned) {
		t.Errorf("the catalog has %q, want %q, which the plans have", listed, planned)
	}
}

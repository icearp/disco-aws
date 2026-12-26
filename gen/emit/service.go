package emit

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/icearp/disco-aws/gen/smithy"
)

// service writes the code of one API service.
type service struct {
	model *smithy.Model

	// writers holds the text of the writer of each structure, by the structure's name.
	writers map[string]string
	errs    []error
}

func newService(model *smithy.Model) *service {
	return &service{model: model, writers: map[string]string{}}
}

// fail notes something that no code can be written for.
func (s *service) fail(what string, arguments ...any) {
	s.errs = append(s.errs, fmt.Errorf("%w for the service %s: "+what, append([]any{ErrCannotEmit, s.model.Service}, arguments...)...))
}

// files returns the three Go files of the service, for the operations and inputs in use.
func (s *service) files(used inputs) ([]File, error) {
	var calls, answers, table strings.Builder
	for _, name := range slices.Sorted(maps.Keys(used)) {
		at := slices.IndexFunc(s.model.Operations, func(o *smithy.Operation) bool { return o.Name == name })
		if at < 0 {
			s.fail("its API model has no operation %s", name)
			continue
		}
		operation := s.model.Operations[at]
		pages := s.pagesOf(operation)
		calls.WriteString(s.stub(operation, pages, used[name]))
		fmt.Fprintf(&answers, "func write%sAnswer(v *sdk.%sOutput) engine.Object {\n%s}\n\n", name, name, s.members(operation.Output, ofPages(operation)))
		fmt.Fprintf(&table, "%q: call%s(client),\n", name, name)
	}
	for _, name := range slices.Sorted(maps.Keys(s.writers)) {
		answers.WriteString(s.writers[name])
	}

	sdk := path.Join(modulePath, s.model.Service)
	imports := fmt.Sprintf("sdk %q\n", sdk)
	if strings.Contains(answers.String(), "types.") {
		imports += fmt.Sprintf("%q\n", sdk+"/types")
	}
	texts := []struct{ name, text string }{
		{"calls.go", "import (\n\"context\"\n\n" + s.importsOfCalls(calls.String(), sdk) + "\n\"github.com/icearp/disco-aws/internal/engine\"\n)\n\n" + calls.String()},
		{"register.go", registerOf(sdk, table.String())},
		{"shapes.go", "import (\n" + imports + "\n\"github.com/icearp/disco-aws/internal/engine\"\n)\n\n" + answers.String()},
	}
	files := make([]File, 0, len(texts))
	for _, one := range texts {
		file, err := goFile(path.Join(s.model.Service, one.name), "package "+s.model.Service+"\n\n"+one.text)
		files, s.errs = append(files, file), append(s.errs, err)
	}
	return files, errors.Join(s.errs...)
}

// importsOfCalls returns the SDK's packages that the stubs use.
func (s *service) importsOfCalls(calls, sdk string) string {
	imports := fmt.Sprintf("sdk %q\n", sdk)
	if strings.Contains(calls, "types.") {
		imports += fmt.Sprintf("%q\n", sdk+"/types")
	}
	return imports
}

// registerOf returns the text of register.go: the plans, and the table of the stubs.
func registerOf(sdk, table string) string {
	return fmt.Sprintf(`import (
	_ "embed"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdk %q

	"github.com/icearp/disco-aws/internal/engine"
)

//go:embed plans.json
var plans []byte

// Plans returns the text of the plans whose list call is one of this service's.
func Plans() []byte { return plans }

// Calls returns the stubs of the service, by the operation. They call the Region and use the
// credentials of the configuration.
func Calls(config aws.Config) map[string]engine.Call {
	client := sdk.NewFromConfig(config)
	return map[string]engine.Call{
%s	}
}
`, sdk, table)
}

// pages are the members that say how an answer goes on: the input that takes the token of a
// page, the member of the answer that holds the next token, and the one that says that the
// answer is cut short. Each is empty where the operation has none.
type pages struct{ input, output, cut string }

// tokensOf returns the paging members of an operation. Where the model does not say that it
// answers in pages, the names of its members do: measured on December 24, 2026, 16 operations
// that the plans of the six services call have a token and no paging data in the model.
func tokensOf(operation *smithy.Operation) pages {
	var found pages
	for _, member := range operation.Output.Members {
		if strings.HasSuffix(strings.ToLower(member.Name), "truncated") {
			found.cut = member.Name
		}
	}
	if operation.TokenOutput != "" {
		found.input, found.output = operation.TokenInput, operation.TokenOutput
		return found
	}
	for _, pair := range [][2]string{{"NextToken", "NextToken"}, {"ContinuationToken", "NextContinuationToken"}, {"Marker", "NextMarker"}, {"Marker", "Marker"}} {
		_, takes := operation.Input.Member(pair[0])
		_, gives := operation.Output.Member(pair[1])
		if takes && gives {
			found.input, found.output = pair[0], pair[1]
			return found
		}
	}
	return found
}

// ofPages returns the members of an answer that are about its pages, and so no part of what AWS
// says about a resource. An answer can repeat the token that it was asked with.
func ofPages(operation *smithy.Operation) []string {
	found := tokensOf(operation)
	if found.output == "" {
		return nil
	}
	return slices.DeleteFunc([]string{found.output, found.input, found.cut}, func(name string) bool { return name == "" })
}

// pagesOf returns the paging members of an operation, after a check that its tokens are text of
// the request and the answer themselves. An operation that marks its answer as cut short and
// has no such pair is one whose resources would be listed in part and reported as all.
func (s *service) pagesOf(operation *smithy.Operation) pages {
	found := tokensOf(operation)
	if found.output != "" {
		in, takes := operation.Input.Member(found.input)
		out, gives := operation.Output.Member(found.output)
		if !takes || !gives || in.Shape.Kind != smithy.String || out.Shape.Kind != smithy.String {
			s.fail("%s has the token of a page at %q and %q, where its request or its answer has no text", operation.Name, found.input, found.output)
		}
		return found
	}
	for _, member := range operation.Output.Members {
		isText := member.Shape.Kind == smithy.String
		if member.Name == found.cut || isText && strings.HasPrefix(strings.ToLower(member.Name), "next") {
			s.fail("the answer of %s has the member %s, so it can be one of several pages, and no input takes the token of the next", operation.Name, member.Name)
		}
	}
	return found
}

// stub returns the text of the stub of an operation.
func (s *service) stub(operation *smithy.Operation, token pages, used map[string]bool) string {
	var fields strings.Builder
	for _, name := range slices.Sorted(maps.Keys(used)) {
		fmt.Fprintf(&fields, "%s: %s,\n", exported(name), s.input(operation, name))
	}
	parameter, page := "_", "return write"+operation.Name+`Answer(answer), "", nil`
	if token.output != "" {
		cut := "nil"
		if token.cut != "" {
			cut = "answer." + exported(token.cut)
		}
		parameter = "token"
		page = fmt.Sprintf("next, err := engine.NextPage(answer.%s, %s)\nreturn write%sAnswer(answer), next, err", exported(token.output), cut, operation.Name)
		fmt.Fprintf(&fields, "%s: engine.Token(token),\n", exported(token.input))
	}
	return fmt.Sprintf(`func call%[1]s(client *sdk.Client) engine.Call {
	return func(ctx context.Context, given engine.Object, %[2]s string) (engine.Object, string, error) {
		in := engine.ReadInputs(given)
		request := &sdk.%[1]sInput{%[3]s}
		if err := in.Err(); err != nil {
			return nil, "", err
		}
		answer, err := client.%[1]s(ctx, request)
		if err != nil {
			return nil, "", err
		}
		%[4]s
	}
}

`, operation.Name, parameter, "\n"+fields.String(), page)
}

// input returns the expression that reads one input of a call.
func (s *service) input(operation *smithy.Operation, name string) string {
	member, has := operation.Input.Member(name)
	if !has {
		s.fail("%s has no input %s", operation.Name, name)
		return ""
	}
	if member.Shape.Kind == smithy.List {
		return s.listInput(operation, member)
	}
	switch {
	case len(member.Shape.Enum) > 0:
		return fmt.Sprintf("engine.EnumInput[types.%s](in, %q)", exported(member.Shape.Name), name)
	case member.Shape.Kind == smithy.String:
		return fmt.Sprintf("in.Text(%q)", name)
	case member.Shape.Kind == smithy.Long && !member.Default:
		return fmt.Sprintf("in.Whole(%q)", name)
	case member.Shape.Kind == smithy.Integer && member.Default:
		return fmt.Sprintf("in.Int32OrZero(%q)", name)
	case member.Shape.Kind == smithy.Integer:
		return fmt.Sprintf("in.Int32(%q)", name)
	case member.Shape.Kind == smithy.Boolean && member.Default:
		return fmt.Sprintf("in.Bool(%q)", name)
	default:
		s.fail("a plan fills the input %s of %s, which is of the kind %s", name, operation.Name, member.Shape.Kind)
	}
	return ""
}

// listInput returns the expression that reads an input that is a list.
func (s *service) listInput(operation *smithy.Operation, member smithy.Member) string {
	element := member.Shape.Element
	switch {
	case element.Kind == smithy.String && len(element.Enum) == 0:
		return fmt.Sprintf("in.Texts(%q)", member.Name)
	case element.Kind == smithy.Structure:
		return fmt.Sprintf("engine.Structures[types.%s](in, %q)", exported(element.Name), member.Name)
	default:
		s.fail("a plan fills the input %s of %s, which is a list of the kind %s", member.Name, operation.Name, element.Kind)
		return ""
	}
}

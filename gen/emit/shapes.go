package emit

import (
	"fmt"
	"slices"
	"strings"

	"github.com/icearp/disco-aws/gen/smithy"
)

// members returns the body of the writer of a structure, without the members to leave out.
func (s *service) members(shape *smithy.Shape, leaveOut []string) string {
	var text strings.Builder
	text.WriteString("out := engine.Object{}\n")
	for _, member := range shape.Members {
		if !slices.Contains(leaveOut, member.Name) {
			text.WriteString(s.member(member))
		}
	}
	text.WriteString("return out\n")
	return text.String()
}

// member returns the statement that writes one member of a structure.
func (s *service) member(member smithy.Member) string {
	field, shape := "v."+exported(member.Name), member.Shape
	switch {
	case len(shape.Enum) > 0:
		return fmt.Sprintf("engine.PutEnum(out, %q, %s)\n", member.Name, field)
	case shape.Kind == smithy.Blob:
		return fmt.Sprintf("engine.PutBytes(out, %q, %s)\n", member.Name, field)
	case shape.Kind == smithy.List:
		return fmt.Sprintf("engine.PutList(out, %q, %s, %s)\n", member.Name, field, s.writer(shape.Element))
	case shape.Kind == smithy.Map:
		return fmt.Sprintf("engine.PutMap(out, %q, %s, %s)\n", member.Name, field, s.writer(shape.Value))
	case slices.Contains([]smithy.Kind{smithy.Boolean, smithy.Integer, smithy.Long, smithy.Double}, shape.Kind):
		return fmt.Sprintf("engine.PutScalar(out, %q, %s)\n", member.Name, field)
	case shape.Union:
		// The SDK has an interface for a union, and so no pointer to one.
		return fmt.Sprintf("if %[2]s != nil {\nout[%[1]q] = %[3]s(%[2]s)\n}\n", member.Name, field, s.union(shape))
	}
	return fmt.Sprintf("engine.Put(out, %q, %s, %s)\n", member.Name, field, s.writer(shape))
}

// writer returns the expression of the writer of a value. It names the type of the value where
// a writer takes several, because Go cannot tell it from a list inside a list or a map.
func (s *service) writer(shape *smithy.Shape) string {
	switch shape.Kind {
	case smithy.String:
		if len(shape.Enum) > 0 {
			return "engine.Text[types." + exported(shape.Name) + "]"
		}
		return "engine.Text[string]"
	case smithy.Timestamp:
		return "engine.Time"
	case smithy.Boolean:
		return "engine.Bool"
	case smithy.Integer:
		return "engine.Integer[int32]"
	case smithy.Long:
		return "engine.Integer[int64]"
	case smithy.Double:
		return "engine.Decimal"
	case smithy.Blob:
		return "engine.Bytes"
	case smithy.List:
		return "engine.List(" + s.writer(shape.Element) + ")"
	case smithy.Map:
		return "engine.Map(" + s.writer(shape.Value) + ")"
	case smithy.Structure:
		return s.structure(shape)
	default:
		s.fail("the shape %s is of the kind %s", shape.Name, shape.Kind)
		return ""
	}
}

// structure returns the name of the writer of a structure, and writes it once.
func (s *service) structure(shape *smithy.Shape) string {
	name := "write" + exported(shape.Name)
	if _, written := s.writers[name]; written {
		return name
	}
	if shape.Union {
		s.fail("the shape %s is a union, and not a member of a structure", shape.Name)
	}
	// A structure can hold itself, so it is noted before its members are written.
	s.writers[name] = ""
	s.writers[name] = fmt.Sprintf("func %s(v *types.%s) engine.Value {\n%s}\n\n", name, exported(shape.Name), s.members(shape, nil))
	return name
}

// union returns the name of the writer of a union, and writes it once. A member that the SDK does
// not know has the value null: the SDK gives its name, and nothing that can be read.
func (s *service) union(shape *smithy.Shape) string {
	name := "write" + exported(shape.Name)
	if _, written := s.writers[name]; written {
		return name
	}
	s.writers[name] = ""
	var cases strings.Builder
	for _, member := range shape.Members {
		fmt.Fprintf(&cases, "case *types.%sMember%s:\nout[%q] = %s(&one.Value)\n", exported(shape.Name), exported(member.Name), member.Name, s.writer(member.Shape))
	}
	s.writers[name] = fmt.Sprintf("func %s(v types.%s) engine.Value {\nout := engine.Object{}\nswitch one := v.(type) {\n%scase *types.UnknownUnionMember:\nout[one.Tag] = nil\n}\nreturn out\n}\n\n", name, exported(shape.Name), cases.String())
	return name
}

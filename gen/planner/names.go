package planner

import (
	"regexp"
	"slices"
	"strings"

	"github.com/icearp/disco-aws/gen/smithy"
)

var (
	readName     = regexp.MustCompile(`^(Get|List|Describe|Search|BatchGet|Lookup)`)
	listVerb     = regexp.MustCompile(`^(List|Describe|Search|Get)`)
	tagOperation = regexp.MustCompile(`^(List|Describe|Get)\w*Tag`)
	documentName = regexp.MustCompile(`([Pp]olicy|Document)$`)
	createdName  = regexp.MustCompile(`(Create|Creation|Created)(d?Date|Time|At|Timestamp)$|^StartTime$`)
	zoneName     = regexp.MustCompile(`AvailabilityZones?$`)
	removeVerb   = regexp.MustCompile(`^(Delete|Remove|Revoke|Disassociate|Deregister|Disable)`)
	tagsAtEnd    = regexp.MustCompile(`Tags?$`)
	namePart     = regexp.MustCompile(`(name|id)$`)
	formatPart   = regexp.MustCompile(`\$\{([^}]+)\}`)
	noLetter     = regexp.MustCompile(`[^a-z0-9]`)
)

// squash returns a name in lower case with nothing but its letters and digits.
func squash(name string) string {
	return noLetter.ReplaceAllString(strings.ToLower(name), "")
}

// singular returns the singular of an English plural that a name ends in.
func singular(name string) string {
	for _, ending := range [][2]string{{"ies", "y"}, {"sses", "ss"}, {"yses", "ysis"}, {"s", ""}} {
		if stem, has := strings.CutSuffix(name, ending[0]); has {
			return stem + ending[1]
		}
	}
	return name
}

// ownName returns a type's name without its namespace: Instance for AWS::EC2::Instance.
func ownName(typeName string) string {
	return typeName[strings.LastIndex(typeName, ":")+1:]
}

// namespace returns what a type's own name follows: AWS::EC2:: for AWS::EC2::Instance.
func namespace(typeName string) string {
	return strings.TrimSuffix(typeName, ownName(typeName))
}

// noun returns what a read operation is named after: SecurityGroupRules for
// DescribeSecurityGroupRules.
func noun(operation *smithy.Operation) string {
	return listVerb.ReplaceAllString(operation.Name, "")
}

// listedNoun returns the squashed name of one of the things that an operation lists.
func listedNoun(operation *smithy.Operation) string {
	return squash(singular(noun(operation)))
}

// withoutNoun returns a member's name without the type's own name in front of it: Name for
// RuntimeName of a Runtime. It returns empty text for a member that is not named so.
func withoutNoun(typeName, member string) string {
	own := ownName(typeName)
	if len(member) <= len(own) || !strings.EqualFold(member[:len(own)], own) {
		return ""
	}
	return member[len(own):]
}

// like returns the name of the member that is spelled like a name, in letters of either
// case, or empty text for none.
func like(members []string, name string) string {
	at := slices.IndexFunc(members, func(member string) bool { return name != "" && strings.EqualFold(member, name) })
	if at < 0 {
		return ""
	}
	return members[at]
}

// removes reports whether an operation is named like one that removes a resource, and not
// like one that removes tags.
func removes(operation *smithy.Operation) bool {
	return removeVerb.MatchString(operation.Name) && !tagsAtEnd.MatchString(operation.Name)
}

// memberNames returns the names of a shape's members, in the order of the model.
func memberNames(shape *smithy.Shape) []string {
	names := make([]string, 0, len(shape.Members))
	for _, member := range shape.Members {
		names = append(names, member.Name)
	}
	return names
}

// required returns the names of an operation's required inputs, in the order of the model.
func required(operation *smithy.Operation) []string {
	var names []string
	for _, member := range operation.Input.Members {
		if member.Required {
			names = append(names, member.Name)
		}
	}
	return names
}

// inputShape returns the shape of an input that the operation has.
func inputShape(operation *smithy.Operation, name string) *smithy.Shape {
	member, _ := operation.Input.Member(name)
	return member.Shape
}

// lists returns the members of an operation's answer that are lists.
func lists(operation *smithy.Operation) []string {
	var names []string
	for _, member := range operation.Output.Members {
		if member.Shape.Kind == smithy.List {
			names = append(names, member.Name)
		}
	}
	return names
}

// twins returns the lists of an answer that has several and whose elements all have one
// shape, as the IPv4 and the IPv6 reservations of a subnet do.
func twins(operation *smithy.Operation) []string {
	names := lists(operation)
	if len(names) < 2 {
		return nil
	}
	first := inOutput(operation, names[0]).Element
	for _, name := range names {
		if inOutput(operation, name).Element != first {
			return nil
		}
	}
	return names
}

// inOutput returns the shape of a member that the operation's answer has.
func inOutput(operation *smithy.Operation, name string) *smithy.Shape {
	member, _ := operation.Output.Member(name)
	return member.Shape
}

// hasPath reports whether a shape has the member that a path leads to, through "[*]" for
// each element of a list and "*" for each value of a map.
func hasPath(shape *smithy.Shape, path string) bool {
	for part := range strings.SplitSeq(path, ".") {
		name, isList := strings.CutSuffix(part, "[*]")
		member, has := shape.Member(name)
		switch {
		case name == "*" && shape.Kind == smithy.Map:
			shape = shape.Value
		case has:
			shape = member.Shape
		default:
			return false
		}
		if isList && shape.Kind != smithy.List {
			return false
		}
		if isList {
			shape = shape.Element
		}
	}
	return true
}

// itemsPath returns the path to the items that an operation lists, and nothing for an
// operation whose whole answer is one thing.
func itemsPath(operation *smithy.Operation) []string {
	if operation.Items != nil {
		return operation.Items
	}
	names := lists(operation)
	if len(names) != 1 {
		names = twins(operation)
	}
	if len(names) == 0 {
		return nil
	}
	return names[:1]
}

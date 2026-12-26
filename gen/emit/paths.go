package emit

import (
	"slices"
	"strings"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/gen/smithy"
	"github.com/icearp/disco-aws/internal/plan"
)

// addPaths adds the paths of a plan's records to its entry, each from the start of
// Properties. There the listed item's own members are, and the answer of each read under the
// name of its operation.
//
// The grammar of a stored path has no step for the values of a map, so a path that leads to
// one stops at the map.
func addPaths(to *plugin.Collector, one plan.Plan, operations map[[2]string]*smithy.Operation) {
	if list := operations[[2]string{one.List.Service, one.List.Operation}]; list != nil {
		to.Fields = fieldsOf(smithy.ItemShape(list.Output, one.List.Items), "", nil)
	}
	for _, secret := range one.List.Secret {
		if inItem, is := strings.CutPrefix(secret, itemPrefix(one.List.Items)); is {
			to.SecretPaths = append(to.SecretPaths, inItem)
		}
	}
	answers := map[string]string{}
	for _, read := range one.Reads {
		answers[read.Operation] = memberOf(read)
		if operation := operations[[2]string{read.Service, read.Operation}]; operation != nil {
			about := slices.DeleteFunc(fieldsOf(operation.Output, "", nil), func(path string) bool { return isIn(path, ofPages(operation)) })
			to.Fields = append(to.Fields, stored(read, about)...)
		}
		to.SecretPaths = append(to.SecretPaths, stored(read, read.Secret)...)
	}
	to.Volatile, to.Ordered = inRecord(one.Volatile, answers), inRecord(one.Ordered, answers)
	to.Fields, to.Volatile, to.SecretPaths = upToMaps(to.Fields), upToMaps(to.Volatile), upToMaps(to.SecretPaths)
}

// inRecord returns the paths of a plan as paths in the record. Where the path of a plan starts
// with an operation, answers has the path of what that operation gave.
func inRecord(paths []string, answers map[string]string) []string {
	var changed []string
	for _, path := range paths {
		first, rest, _ := strings.Cut(path, ".")
		if answer, has := answers[first]; has {
			path = answer + "." + rest
		}
		changed = append(changed, path)
	}
	return changed
}

// stored returns paths in the answer of a read as paths in the record. It leaves out what the
// plan says is never saved.
func stored(read plan.Call, inAnswer []string) []string {
	var paths []string
	for _, path := range inAnswer {
		if !isIn(path, read.NotSaved) {
			paths = append(paths, memberOf(read)+"."+path)
		}
	}
	return paths
}

// itemPrefix returns what stands before a member of a listed item in a path from the start of
// the answer.
func itemPrefix(items []string) string {
	var prefix strings.Builder
	for _, name := range items {
		prefix.WriteString(name + "[*].")
	}
	return prefix.String()
}

// memberOf returns the path of a read's answer: one answer, or each of several.
func memberOf(read plan.Call) string {
	if read.Repeats() {
		return read.Operation + "[*]"
	}
	return read.Operation
}

// isIn reports whether a path is one of some others, or leads to a part of one.
func isIn(path string, others []string) bool {
	return slices.ContainsFunc(others, func(other string) bool {
		rest, is := strings.CutPrefix(path, other)
		return is && (rest == "" || rest[0] == '.' || rest[0] == '[')
	})
}

// upToMaps cuts each path at the first map that it leads into, and returns the paths in order,
// each once.
func upToMaps(list []string) []string {
	cut := make([]string, 0, len(list))
	for _, path := range list {
		before, _, _ := strings.Cut(path, ".*")
		cut = append(cut, before)
	}
	return inOrder(cut)
}

// fieldsOf returns the paths of the values that a shape holds and that hold nothing else. A
// shape inside itself is not followed: its path stands for all that it holds.
func fieldsOf(shape *smithy.Shape, at string, within []*smithy.Shape) []string {
	if shape == nil || slices.Contains(within, shape) {
		return []string{at}
	}
	within = append(slices.Clone(within), shape)
	switch {
	case shape.Kind == smithy.List:
		return fieldsOf(shape.Element, at+"[*]", within)
	case shape.Kind != smithy.Structure || len(shape.Members) == 0:
		return []string{at}
	}
	var fields []string
	for _, member := range shape.Members {
		path := member.Name
		if at != "" {
			path = at + "." + path
		}
		fields = append(fields, fieldsOf(member.Shape, path, within)...)
	}
	return fields
}

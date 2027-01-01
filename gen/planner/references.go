package planner

import (
	"slices"
	"strings"
	"unicode"

	"github.com/icearp/disco-aws/gen/smithy"
)

// idNames holds the names by which members hold the unique ID of a resource, in lower case,
// each with the types of such resources.
type idNames struct {
	// ofType has the name of each planned type with Id after it, as vpcid. It has the types
	// without a unique ID as well, so that a GoldenCageId is not taken for a CageId.
	ofType map[string][]*draft

	// ofMember has the name of the member that holds the ID in the type's own records, as
	// groupid for a security group.
	ofMember map[string][]*draft
}

// planReferences finds the paths of each plan whose value is the unique ID of a resource,
// perhaps of another type. It comes after the unique ID and the scope of each type are known.
func (g *generator) planReferences() {
	names := idNames{map[string][]*draft{}, map[string][]*draft{}}
	for d := range g.ordered() {
		if !g.planned(d.Type) {
			continue
		}
		own := strings.ToLower(ownName(d.Type)) + "id"
		names.ofType[own] = append(names.ofType[own], d)
		if d.UniqueId != "" {
			member := strings.ToLower(d.UniqueId)
			names.ofMember[member] = append(names.ofMember[member], d)
		}
	}
	leftOut := map[string]bool{}
	for d := range g.ordered() {
		if !g.planned(d.Type) {
			continue
		}
		search := &referenceSearch{draft: d, names: names, leftOut: leftOut}
		search.in(d.item, "", nil)
		for _, read := range d.Reads {
			search.in(g.catalog.in(read.Service, read.Operation).Output, read.Operation, nil)
		}
		d.References = slices.Compact(slices.Sorted(slices.Values(search.found)))
	}
	g.idsLeftOut = sortedKeys(leftOut)
}

// referenceSearch looks for the reference paths of one plan. leftOut gets the name of each
// member that looks like an ID and leads to no type.
type referenceSearch struct {
	draft   *draft
	names   idNames
	leftOut map[string]bool
	found   []string
}

// in looks in a shape and all that it holds, but for the values of a map: no path of a record
// leads to them.
func (s *referenceSearch) in(shape *smithy.Shape, at string, within []*smithy.Shape) {
	if slices.Contains(within, shape) {
		return
	}
	within = append(slices.Clone(within), shape)
	if shape.Kind == smithy.List {
		s.in(shape.Element, at+"[*]", within)
		return
	}
	_, hasArn := shape.Member("Arn")
	for _, member := range shape.Members {
		path := join(at, member.Name)
		name, valuePath := idOf(member, path)
		switch {
		case name == "":
			if s.isNamedAfterType(typeIdOf(member)) {
				s.leftOut[member.Name] = true
			}
			s.in(member.Shape, path, within)
		case hasArn && s.isMemberOf(name):
			// The ARN beside the ID is that of the same resource, and has an edge.
		case path == s.draft.UniqueId:
			// The resource's own ID.
		case s.isMemberOf(name) || s.isNamedAfterType(name):
			s.found = append(s.found, valuePath)
		default:
			s.leftOut[member.Name] = true
		}
	}
}

// idOf returns the name of the ID that a member holds, in the singular, and the path of its
// values. The name is empty for a member that is not text, or a list of text, named so.
func idOf(member smithy.Member, path string) (name, valuePath string) {
	name, valuePath = member.Name, path
	kind := member.Shape.Kind
	if kind == smithy.List {
		kind, valuePath = member.Shape.Element.Kind, path+"[*]"
		if stem, isPlural := strings.CutSuffix(name, "s"); isPlural {
			name = stem
		}
	}
	if kind != smithy.String || !strings.HasSuffix(name, "Id") && !strings.HasSuffix(name, "ID") {
		return "", ""
	}
	return name, valuePath
}

// typeIdOf returns what the name of a member with text would be if it ended in Id: SubnetId for a
// SubnetIdentifier, and for a list with the name Subnets. It is empty for a member without text.
func typeIdOf(member smithy.Member) string {
	name, kind := member.Name, member.Shape.Kind
	if kind == smithy.List {
		name, kind = strings.TrimSuffix(name, "s"), member.Shape.Element.Kind
	}
	if kind != smithy.String {
		return ""
	}
	return strings.TrimSuffix(name, "Identifier") + "Id"
}

// isMemberOf reports whether a name is that of the member which holds the unique ID in the
// records of a type of the same service. Another service can use the name for something else:
// a Kafka consumer group has a GroupId too.
func (s *referenceSearch) isMemberOf(name string) bool {
	return slices.ContainsFunc(s.names.ofMember[strings.ToLower(name)], func(target *draft) bool {
		return target.prefix == s.draft.prefix && s.meets(target)
	})
}

// isNamedAfterType reports whether a name ends in that of a type with Id after it, as
// TargetSubnetId does. Of several such types the one with the longest name counts.
func (s *referenceSearch) isNamedAfterType(name string) bool {
	for start, letter := range name {
		if start > 0 && !unicode.IsUpper(letter) {
			continue
		}
		if targets := s.names.ofType[strings.ToLower(name[start:])]; targets != nil {
			return slices.ContainsFunc(targets, func(target *draft) bool { return target.UniqueId != "" && s.meets(target) })
		}
	}
	return false
}

// meets reports whether the core can find a resource of a type by its unique ID from a record
// of the draft: it looks in the Region of the record alone, and a global resource is in none.
func (s *referenceSearch) meets(target *draft) bool {
	return target.Global == s.draft.Global
}

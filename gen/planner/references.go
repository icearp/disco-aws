package planner

import (
	"fmt"
	"iter"
	"slices"
	"strings"
	"unicode"

	"github.com/icearp/disco-aws/gen/hints"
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
		search := &referenceSearch{g: g, draft: d, names: names, service: d.lister.Service, leftOut: leftOut}
		search.in(d.item, "", nil)
		for _, read := range d.Reads {
			search.service = read.Service
			search.in(g.catalog.in(read.Service, read.Operation).Output, read.Operation, nil)
		}
		d.References = slices.Compact(slices.Sorted(slices.Values(search.found)))
		d.Placeholders = slices.Compact(slices.Sorted(slices.Values(search.words)))
	}
	g.idsLeftOut = sortedKeys(leftOut)
}

// referenceSearch looks for the reference paths of one plan, in the answers of one service at a
// time. leftOut gets the name of each member that looks like an ID and leads to no type, and words
// gets those that can stand in place of an ID.
type referenceSearch struct {
	g       *generator
	draft   *draft
	names   idNames
	service string
	leftOut map[string]bool
	found   []string
	words   []string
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
		if s.followHint(s.service+":"+shape.Name+":"+member.Name, member, path) {
			continue
		}
		name := idOf(member)
		switch {
		case name == "":
			if slices.ContainsFunc(s.names.typesIn(typeIdOf(member)), hasUniqueId) {
				s.leftOut[member.Name] = true
			}
			s.in(member.Shape, path, within)
		case hasArn && s.isMemberOf(name):
			// The ARN beside the ID is that of the same resource, and has an edge.
		case path == s.draft.UniqueId:
			// The resource's own ID.
		case s.isMemberOf(name) || s.isNamedAfterType(name):
			s.found = append(s.found, valuePath(member, path))
		default:
			s.leftOut[member.Name] = true
		}
	}
}

// followHint does what a hint says of a member, and reports whether there is one.
func (s *referenceSearch) followHint(target string, member smithy.Member, path string) bool {
	hinted, has := hints.Lookup[hints.Holding](s.g.hints, hints.HoldsId, target)
	if !has {
		return false
	}
	if _, hasText := textOf(member); !hasText {
		s.g.fail(fmt.Errorf("%w: the hint %s for %s names a member that holds no text", ErrHint, hints.HoldsId, target))
	}
	if hinted.Holds {
		s.found = append(s.found, valuePath(member, path))
		s.words = append(s.words, hinted.Except...)
	}
	return true
}

// valuePath returns the path of the values of a member: that of each element, for a list.
func valuePath(member smithy.Member, path string) string {
	if member.Shape.Kind == smithy.List {
		return path + "[*]"
	}
	return path
}

// textOf returns the name of a member that is text or a list of text, in the singular for a list,
// and reports whether it is one.
func textOf(member smithy.Member) (name string, hasText bool) {
	if member.Shape.Kind == smithy.List {
		return strings.TrimSuffix(member.Name, "s"), member.Shape.Element.Kind == smithy.String
	}
	return member.Name, member.Shape.Kind == smithy.String
}

// idOf returns the name of the ID that a member holds, in the singular. It is empty for a member
// that holds no text, or is not named so.
func idOf(member smithy.Member) string {
	name, hasText := textOf(member)
	if !hasText || !strings.HasSuffix(name, "Id") && !strings.HasSuffix(name, "ID") {
		return ""
	}
	return name
}

// typeIdOf returns what the name of a member with text would be if it ended in Id: SubnetId for a
// SubnetIdentifier, and for a list with the name Subnets. It is empty for a member without text.
func typeIdOf(member smithy.Member) string {
	name, hasText := textOf(member)
	if !hasText {
		return ""
	}
	return strings.TrimSuffix(name, "Identifier") + "Id"
}

// isMemberOf reports whether a name is that of the member which holds the unique ID in the
// records of a type of the same service. Another service can use the name for something else:
// a Kafka consumer group has a GroupId too. A word can stand before a name of several words, as
// in SourceTransitGatewayAttachmentId. A name such as PoolId says too little for that.
func (s *referenceSearch) isMemberOf(name string) bool {
	for start := range wordsOf(name) {
		isWhole := start == 0
		for _, target := range s.names.ofMember[strings.ToLower(name[start:])] {
			if target.prefix == s.draft.prefix && s.meets(target) && (isWhole || hasSeveralWords(target.UniqueId)) {
				return true
			}
		}
	}
	return false
}

// wordsOf yields where each word of a name starts. Each capital letter starts one.
func wordsOf(name string) iter.Seq[int] {
	return func(yield func(int) bool) {
		for start, letter := range name {
			if (start == 0 || unicode.IsUpper(letter)) && !yield(start) {
				return
			}
		}
	}
}

// hasSeveralWords reports whether the name of an ID has more than one word before Id.
func hasSeveralWords(name string) bool {
	count := 0
	for range wordsOf(strings.TrimSuffix(name, "Id")) {
		count++
	}
	return count > 1
}

// isNamedAfterType reports whether a name ends in that of a type with Id after it, and the core
// can find such a resource.
func (s *referenceSearch) isNamedAfterType(name string) bool {
	return slices.ContainsFunc(s.names.typesIn(name), func(target *draft) bool { return hasUniqueId(target) && s.meets(target) })
}

// typesIn returns the types whose name with Id after it ends a name, as a subnet's does for
// TargetSubnetId. Of several such names the longest one counts.
func (n idNames) typesIn(name string) []*draft {
	for start := range wordsOf(name) {
		if targets := n.ofType[strings.ToLower(name[start:])]; targets != nil {
			return targets
		}
	}
	return nil
}

func hasUniqueId(d *draft) bool { return d.UniqueId != "" }

// meets reports whether the core can find a resource of a type by its unique ID from a record
// of the draft: it looks in the Region of the record alone, and a global resource is in none.
func (s *referenceSearch) meets(target *draft) bool {
	return target.Global == s.draft.Global
}

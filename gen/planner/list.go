package planner

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/icearp/disco-aws/gen/hints"
	"github.com/icearp/disco-aws/gen/smithy"
	"github.com/icearp/disco-aws/internal/plan"
)

// namedAfter narrows a wildcard action, such as ec2:Describe*, to the read operations that
// are named after the type.
func (g *generator) namedAfter(d *draft, action string) []*smithy.Operation {
	prefix, pattern, _ := strings.Cut(action, ":")
	if prefix != d.prefix {
		return nil
	}
	return slices.DeleteFunc(g.catalog.matching(prefix, pattern), func(o *smithy.Operation) bool {
		return !readName.MatchString(o.Name) || o.Deprecated || listedNoun(o) != squash(ownName(d.Type))
	})
}

// readOperations returns the read operations of the type's own service that the actions of
// one CloudFormation handler stand for. It notes each action that gives none, with the
// reason.
func (g *generator) readOperations(d *draft, handler string) []*smithy.Operation {
	var found []*smithy.Operation
	for _, action := range d.schema.Handlers[handler] {
		for _, operation := range g.readsOf(d, action) {
			if !slices.ContainsFunc(found, func(o *smithy.Operation) bool { return o.Name == operation.Name }) {
				found = append(found, operation)
			}
		}
	}
	return found
}

// denial returns the entry of a deny-list that names an operation, by its own name or by that
// of the IAM action that allows it, or empty text. The two names differ for some operations:
// s3:GetEncryptionConfiguration allows GetBucketEncryption.
func (g *generator) denial(prefix, operation, action string) string {
	for _, name := range []string{strings.ToLower(prefix + ":" + operation), strings.ToLower(action)} {
		if g.denied[name] {
			return name
		}
	}
	return ""
}

// withoutDenied returns the operations that no deny-list names, and notes the others.
func (g *generator) withoutDenied(d *draft, operations []*smithy.Operation) []*smithy.Operation {
	return slices.DeleteFunc(operations, func(o *smithy.Operation) bool {
		name := g.denial(d.prefix, o.Name, g.actionOf[o])
		if name != "" {
			d.denied = append(d.denied, name)
		}
		return name != ""
	})
}

// readsOf returns the read operations that one IAM action of a handler stands for.
func (g *generator) readsOf(d *draft, action string) []*smithy.Operation {
	lowered := strings.ToLower(action)
	known := g.catalog.actions[lowered]
	var operations []*smithy.Operation
	switch prefix, _, _ := strings.Cut(lowered, ":"); {
	case g.denied[lowered]:
		d.denied = append(d.denied, lowered)
		return nil
	case strings.Contains(action, "*"):
		operations = g.namedAfter(d, lowered)
		if len(operations) == 0 {
			d.leaveOut(action, "a wildcard that no read operation named after the type matches")
		}
		for _, operation := range operations {
			g.allowByName(d, operation)
		}
		return g.withoutDenied(d, operations)
	case prefix != d.prefix:
		d.leaveOut(action, "an action of another service")
		return nil
	case known.Writes:
		d.leaveOut(action, "not a read")
		return nil
	case known.DataPlane:
		d.leaveOut(action, "reads the data in a resource")
		return nil
	}
	for _, operation := range g.catalog.allowedBy(action) {
		if readName.MatchString(operation.Name) {
			g.allow(operation, action)
			operations = append(operations, operation)
		}
	}
	if len(operations) == 0 {
		d.leaveOut(action, "no read operation found for it")
	}
	return g.withoutDenied(d, operations)
}

// chooseList returns the operation that lists a type, or nil with a miss.
func (g *generator) chooseList(d *draft) *smithy.Operation {
	var candidates []*smithy.Operation
	if _, has := d.schema.Handlers["list"]; has {
		candidates = slices.DeleteFunc(g.readOperations(d, "list"), func(o *smithy.Operation) bool { return !listVerb.MatchString(o.Name) })
	} else {
		candidates = slices.DeleteFunc(g.readOperations(d, "read"), func(o *smithy.Operation) bool { return len(required(o)) > 0 })
		// The reads are planned from the same handler later, and noted then.
		d.denied, d.setAside = nil, nil
	}
	candidates = narrow(candidates, func(o *smithy.Operation) bool { return !tagOperation.MatchString(o.Name) })
	candidates = narrow(candidates, func(o *smithy.Operation) bool { return len(lists(o)) > 0 })
	candidates = narrow(candidates, func(o *smithy.Operation) bool { return len(required(o)) == 0 })
	if len(candidates) == 1 {
		return candidates[0]
	}
	named := slices.DeleteFunc(slices.Clone(candidates), func(o *smithy.Operation) bool { return listedNoun(o) != squash(ownName(d.Type)) })
	if len(named) == 1 {
		return named[0]
	}
	if len(candidates) == 0 {
		d.miss(noList + "none found")
		return nil
	}
	d.miss(noList + "several: " + strings.Join(sortedNames(candidates), ", "))
	return nil
}

// noList starts the miss of a type that no operation is found to list.
const noList = "list operation: "

// narrow returns the operations that a test keeps, or all of them where it keeps none.
func narrow(operations []*smithy.Operation, keep func(*smithy.Operation) bool) []*smithy.Operation {
	kept := slices.DeleteFunc(slices.Clone(operations), func(o *smithy.Operation) bool { return !keep(o) })
	if len(kept) == 0 {
		return operations
	}
	return kept
}

// sortedNames returns the names of operations in order.
func sortedNames(operations []*smithy.Operation) []string {
	var names []string
	for _, operation := range operations {
		names = append(names, operation.Name)
	}
	slices.Sort(names)
	return names
}

// markParts marks each type that is a part of another, or the same resource as another.
//
// A type is a part when its list call is named after the other type. One with no list call
// of its own is a part when the other type's read handler has all its read actions, or when
// its name starts with the other type's.
func (g *generator) markParts() {
	for d := range g.ordered() {
		if same, has := hints.Lookup[string](g.hints, hints.SameResourceAs, d.Type); has {
			g.markSameResource(d, same)
			continue
		}
		owner := g.wholeOf(d)
		if owner == "" || owner == d.Type || g.drafts[owner] == nil {
			continue
		}
		d.partOf, d.misses = owner, nil
		d.partCalls = g.callsOfPart(d)
	}
}

// wholeOf returns the type that a type is a part of by a hint or by the rules, or empty text.
func (g *generator) wholeOf(d *draft) string {
	if owner, hinted := hints.Lookup[string](g.hints, hints.BelongsTo, d.Type); hinted {
		if g.drafts[owner] == nil {
			g.fail(fmt.Errorf("%w: the hint %s for %s names %s, which the generator does not plan", ErrHint, hints.BelongsTo, d.Type, owner))
		}
		return owner
	}
	if d.lister != nil {
		return g.namesake(d)
	}
	return cmp.Or(g.readerOf(d), g.longestPrefix(d))
}

// markSameResource marks a type whose resources another type records through another call.
func (g *generator) markSameResource(d *draft, other string) {
	if g.drafts[other] == nil {
		g.fail(fmt.Errorf("%w: the hint %s for %s names %s, which the generator does not plan", ErrHint, hints.SameResourceAs, d.Type, other))
		return
	}
	d.partOf, d.sameResource, d.misses = other, true, nil
	d.partReason = "the same resource as that type, which reads it through another call"
	d.partCalls = g.callsOfPart(d)
}

// namesake returns the type of the same namespace that the list call of a type is named
// after, or empty text.
func (g *generator) namesake(d *draft) string {
	for other := range g.ordered() {
		if namespace(other.Type) == namespace(d.Type) && squash(ownName(other.Type)) == listedNoun(d.lister) {
			return other.Type
		}
	}
	return ""
}

// readerOf returns the one other type of the namespace whose read handler has all the read
// actions of a type, or empty text.
func (g *generator) readerOf(d *draft) string {
	mine := lowered(d.schema.Handlers["read"])
	var readers []string
	for other := range g.ordered() {
		theirs := lowered(other.schema.Handlers["read"])
		covers := !slices.ContainsFunc(mine, func(action string) bool { return !slices.Contains(theirs, action) })
		if other != d && namespace(other.Type) == namespace(d.Type) && len(mine) > 0 && covers {
			readers = append(readers, other.Type)
		}
	}
	if len(readers) != 1 {
		return ""
	}
	return readers[0]
}

// longestPrefix returns the type of the namespace whose name is the longest that a type's
// name starts with, as AccessPointPolicy starts with AccessPoint.
func (g *generator) longestPrefix(d *draft) string {
	longest := ""
	for other := range g.ordered() {
		starts := namespace(other.Type) == namespace(d.Type) && strings.HasPrefix(ownName(d.Type), ownName(other.Type))
		if other != d && starts && len(other.Type) > len(longest) {
			longest = other.Type
		}
	}
	return longest
}

// lowered returns texts in lower case.
func lowered(texts []string) []string {
	var low []string
	for _, text := range texts {
		low = append(low, strings.ToLower(text))
	}
	return low
}

// readNamedAfter chooses, for a type that no call lists, the one read that is named after
// it. That read is then made once for each parent.
func (g *generator) readNamedAfter(d *draft) {
	named := slices.DeleteFunc(g.readOperations(d, "read"), func(o *smithy.Operation) bool { return squash(noun(o)) != squash(ownName(d.Type)) })
	if len(named) != 1 {
		return
	}
	d.lister = named[0]
	d.misses = slices.DeleteFunc(d.misses, func(miss string) bool { return strings.HasPrefix(miss, noList) })
}

// callsOfPart returns the names of the operations that the data of a part comes from.
func (g *generator) callsOfPart(d *draft) []string {
	names := map[string]bool{}
	for _, operation := range g.readOperations(d, "read") {
		if !tagOperation.MatchString(operation.Name) {
			names[operation.Name] = true
		}
	}
	if d.lister != nil {
		names[d.lister.Name] = true
	}
	return sortedKeys(names)
}

// startList fills the plan's list call but for its inputs, and finds the listed item.
func (g *generator) startList(d *draft) {
	path, hinted := hints.Lookup[[]string](g.hints, hints.ItemsPath, d.Type)
	if !hinted {
		path = d.itemsPath(d.lister)
	}
	d.item = smithy.ItemShape(d.lister.Output, path)
	if d.item == nil {
		g.fail(fmt.Errorf("%w: the hint %s for %s names %s, which the answer of %s does not have", ErrHint, hints.ItemsPath, d.Type, strings.Join(path, "."), d.lister.Name))
		d.item = d.lister.Output
	}
	d.List = plan.List{Call: g.call(d.lister), Items: path}
	members := memberNames(d.item)
	if with, has := hints.Lookup[string](g.hints, hints.OnlyItemsWith, d.Type); has {
		g.checkMembers(d, hints.OnlyItemsWith, members, []string{with})
		d.List.OnlyWith = with
	}
	d.List.EmptyWhen, _ = hints.Lookup[string](g.hints, hints.EmptyWhen, d.Type)
	if where, has := hints.Lookup[map[string]string](g.hints, hints.ItemIsParent, d.Type); has {
		g.checkMembers(d, hints.ItemIsParent, members, sortedKeys(where))
		d.List.ParentWhere = where
	}
	if same := twins(d.lister); len(path) > 0 && slices.Contains(same, path[0]) {
		d.List.MoreItems = slices.DeleteFunc(slices.Clone(same), func(name string) bool { return name == path[0] })
	}
}

// itemsPath returns the path of the listed items in the answer of a call that the plan makes.
// Where the answer has a second list of unlike items it notes a miss, because nothing would
// record those, whether or not the paging data of the API model names the first.
func (d *draft) itemsPath(operation *smithy.Operation) []string {
	path, all := itemsPath(operation), lists(operation)
	alike := len(path) > 0 && slices.Contains(twins(operation), path[0])
	if len(all) > 1 && !alike {
		d.miss("the answer of " + operation.Name + " has several lists of unlike items, " + strings.Join(all, " and "))
	}
	return path
}

// checkMembers fails for a hint about a type that names a member which the listed item does
// not have.
func (g *generator) checkMembers(d *draft, kind hints.Kind, members, named []string) {
	for _, name := range named {
		if !slices.Contains(members, name) {
			g.fail(fmt.Errorf("%w: the hint %s for %s names %s, which the listed item does not have", ErrHint, kind, d.Type, name))
		}
	}
}

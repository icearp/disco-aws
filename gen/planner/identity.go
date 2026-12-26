package planner

import (
	"fmt"
	"slices"
	"strings"

	"github.com/icearp/disco-aws/gen/hints"
	"github.com/icearp/disco-aws/gen/smithy"
	"github.com/icearp/disco-aws/internal/plan"
)

// resourceNames returns the names that the IAM Service Reference may have for a type's
// resource: the hinted one, or else the type's own and that of what its list call lists.
func (g *generator) resourceNames(d *draft) []string {
	if hinted, has := hints.Lookup[string](g.hints, hints.IamResource, d.Type); has {
		return []string{squash(hinted)}
	}
	return []string{squash(ownName(d.Type)), listedNoun(d.lister)}
}

// identify finds the rule for the ResourceId of a type: the item's own ARN member, or else
// the ARN format that matches the type.
//
// A lone ARN member is not enough. Measured on December 3, 2026: in 19 types the only ARN
// in the item belongs to something else, such as an Outpost.
func (g *generator) identify(d *draft) {
	path := g.arnMember(d)
	fromFormat, why := g.fromFormat(d)
	switch {
	case path != "":
		d.ResourceId = plan.ResourceId{Rule: plan.Member, Path: path}
	case fromFormat != nil:
		d.ResourceId = *fromFormat
	case why != "":
		d.miss("ResourceId: " + why)
	default:
		d.noArn = true
	}
}

// arnMember returns the member of the item that holds the resource's own ARN, or empty text
// for none and for several.
func (g *generator) arnMember(d *draft) string {
	if hinted, has := hints.Lookup[string](g.hints, hints.ResourceIdField, d.Type); has {
		g.checkMembers(d, hints.ResourceIdField, memberNames(d.item), []string{hinted})
		return hinted
	}
	own := squash(ownName(d.Type))
	var exact, alike []string
	for _, name := range memberNames(d.item) {
		subject, isArn := strings.CutSuffix(strings.ToLower(name), "arn")
		if !isArn {
			continue
		}
		subject = squash(subject)
		if subject == "" || subject == own || subject == listedNoun(d.lister) {
			exact = append(exact, name)
		}
		if strings.HasSuffix(subject, own) || strings.HasSuffix(own, subject) {
			alike = append(alike, name)
		}
	}
	if len(exact) == 1 {
		return exact[0]
	}
	if len(alike) == 1 {
		return alike[0]
	}
	return ""
}

// fromFormat fills the ARN format that matches the type from the item's members. A format
// matches when it is named exactly like the type, or like what the type's list call lists.
//
// It returns the rule where one format fits, a reason where a format matches and cannot be
// used, and neither where none matches.
func (g *generator) fromFormat(d *draft) (rule *plan.ResourceId, why string) {
	names := g.resourceNames(d)
	if hinted, has := hints.Lookup[string](g.hints, hints.IamResource, d.Type); has && g.catalog.formats[d.prefix][names[0]] == nil {
		g.fail(fmt.Errorf("%w: the hint %s for %s names %s, which the IAM Service Reference does not have", ErrHint, hints.IamResource, d.Type, hinted))
	}
	slices.Sort(names)
	var fitting []plan.ResourceId
	for _, name := range slices.Compact(names) {
		formats := g.catalog.formats[d.prefix][name]
		if len(formats) == 0 {
			continue
		}
		if len(formats) > 1 {
			return nil, "the resource " + name + " has several ARN formats"
		}
		parts := g.bindFormat(d, formats[0])
		if parts == nil {
			why = "the ARN format of " + name + " has a part that matches no member"
			continue
		}
		fitting = append(fitting, plan.ResourceId{Rule: plan.Format, Format: formats[0], Parts: parts})
	}
	if len(fitting) == 1 {
		return &fitting[0], ""
	}
	if len(fitting) > 1 {
		why = "two ARN formats fit"
	}
	return nil, why
}

// bindFormat binds each part of an ARN format that the scan unit does not give to a member
// of the item. It returns nil where a part matches no member.
func (g *generator) bindFormat(d *draft, format string) map[string]string {
	parts := map[string]string{}
	for _, match := range formatPart.FindAllStringSubmatch(format, -1) {
		if fromUnit(match[1]) {
			continue
		}
		member := g.memberFor(d, match[1])
		if member == "" {
			return nil
		}
		parts[match[1]] = member
	}
	return parts
}

// adopt places a type that nothing gives an ARN: it is a part of its parent, or belongs to
// the account.
func (g *generator) adopt(d *draft) {
	d.takeWholeAnswer()
	suppliers := map[string]bool{}
	for _, name := range sortedKeys(d.List.Inputs) {
		binding := d.List.Inputs[name]
		if binding.From == plan.FromParents {
			g.adoptUnderAny(d, binding.Parents)
			return
		}
		if binding.From == plan.FromParent {
			suppliers[binding.Type] = true
		}
	}
	if len(suppliers) == 0 {
		suppliers = g.listedBySameCall(d)
	}
	parents := sortedKeys(suppliers)
	switch {
	case len(parents) == 1:
		d.partOf, d.partReason = parents[0], "no ARN format matches the type"
		d.partCalls = g.callsOfPart(d)
	case len(parents) == 0 && len(required(d.lister)) == 0:
		d.parent = account
		g.identifyChild(d)
	default:
		d.miss("ResourceId: no ARN format matches the type, and no parent type found")
	}
}

// takeWholeAnswer makes the whole answer of the list call the one item, where the list in it
// is a property of the type. The answer is then one resource, and the list is its content.
func (d *draft) takeWholeAnswer() {
	if len(d.List.Items) > 0 && slices.Contains(d.schema.Properties, d.List.Items[0]) {
		d.List.Items, d.item = nil, d.lister.Output
	}
}

// listedBySameCall returns the types with a ResourceId that the same call lists.
func (g *generator) listedBySameCall(d *draft) map[string]bool {
	found := map[string]bool{}
	for other := range g.ordered() {
		if other.identified() && other.prefix == d.prefix && other.List.Operation == d.List.Operation {
			found[other.Type] = true
		}
	}
	return found
}

// adoptUnderAny identifies a type that can be under a parent of any of several types. Only
// a type with one resource under each parent is planned: no type has shown what the key of
// several would be.
func (g *generator) adoptUnderAny(d *draft, parents []plan.Parent) {
	if len(d.List.Items) > 0 {
		d.miss("ResourceId: several parent types, and several resources under each parent")
		return
	}
	d.severalParents = true
	d.ResourceId = plan.ResourceId{Rule: plan.Derived}
	for _, parent := range parents {
		d.ResourceId.Parents = append(d.ResourceId.Parents, parent.Type)
	}
}

// settleParts decides what each part is: contained in calls that are planned already, or a
// resource of its own, because a call of its own returns it.
func (g *generator) settleParts() {
	made := map[string]map[string]bool{}
	for d := range g.ordered() {
		if made[d.prefix] == nil {
			made[d.prefix] = map[string]bool{}
		}
		for _, name := range d.operations() {
			made[d.prefix][name] = d.listed() && d.gap == "" || made[d.prefix][name]
		}
	}
	for d := range g.ordered() {
		if d.partOf == "" || d.sameResource {
			continue
		}
		own := slices.DeleteFunc(slices.Clone(d.partCalls), func(name string) bool { return made[d.prefix][name] })
		if len(d.partCalls) == 0 {
			d.miss("part: no call found that returns it")
		} else if len(own) > 0 {
			g.makeChild(d, own)
		}
	}
}

// makeChild plans a part that has calls of its own as a resource under its parent.
func (g *generator) makeChild(d *draft, own []string) {
	d.parent, d.partOf, d.partReason = d.partOf, "", ""
	operations := make([]*smithy.Operation, 0, len(own))
	for _, name := range own {
		operations = append(operations, g.catalog.byPrefix[d.prefix][strings.ToLower(name)])
	}
	listing := narrow(operations, func(o *smithy.Operation) bool { return len(lists(o)) > 0 })
	if len(listing) > 1 {
		listing = narrow(listing, func(o *smithy.Operation) bool { return squash(noun(o)) == squash(ownName(d.Type)) })
	}
	if len(listing) != 1 {
		d.miss(noList + "several of its own: " + strings.Join(own, ", "))
		return
	}
	d.lister = listing[0]
	g.startList(d)
	d.takeWholeAnswer()
	g.bindList(d)
	g.identifyChild(d)
	g.planReads(d, own)
	g.planFacts(d)
}

// identifyChild identifies a resource by its parent and a key: the hinted members, or else
// the properties of the type's CloudFormation primary identifier that do not name the
// parent. A key that is not hinted is compared with AWS's own delete call.
func (g *generator) identifyChild(d *draft) {
	rule := plan.ResourceId{Rule: plan.Derived, Parents: d.parents()}
	namesParent := lowered(sortedKeys(d.List.Inputs))
	fromInput := slices.ContainsFunc(sortedKeys(d.List.Inputs), func(name string) bool { return d.List.Inputs[name].From == plan.FromParent })
	if d.parent != account && !fromInput {
		rule.ParentMember = g.parentMember(d)
		if rule.ParentMember == "" {
			d.miss("ResourceId: neither an input of the list call nor a member of the item names the parent")
			return
		}
		namesParent = append(namesParent, strings.ToLower(rule.ParentMember))
	}
	wanted, hinted := hints.Lookup[[]string](g.hints, hints.ChildKey, d.Type)
	if !hinted {
		wanted = slices.DeleteFunc(slices.Clone(d.schema.Key), func(name string) bool { return slices.Contains(namesParent, strings.ToLower(name)) })
	}
	if len(d.List.Items) == 0 || (len(wanted) == 0 && rule.ParentMember != "") {
		// A parent has one resource of the type.
		d.ResourceId = rule
		return
	}
	paths, missing := keyPaths(d.item, wanted)
	if len(missing) > 0 || len(wanted) == 0 {
		d.miss("ResourceId: these parts of the key match no member: " + strings.Join(missing, ", "))
		return
	}
	rule.Key = paths
	if !hinted {
		g.compareWithDelete(d, &rule, namesParent)
	}
	d.ResourceId = rule
}

// parentMember names the member that holds the parent's ID, for a list call that takes no
// parent. It is one that the item and the parent's item both have, named after the parent's
// type with Id after it, or the hinted one.
func (g *generator) parentMember(d *draft) string {
	hinted, _ := hints.Lookup[string](g.hints, hints.ParentField, d.Type)
	parent := g.drafts[d.parent]
	if parent.item == nil {
		// The parent is a part itself, and nothing has listed it yet.
		return ""
	}
	theirs := memberNames(parent.item)
	named := slices.DeleteFunc(memberNames(d.item), func(name string) bool {
		if hinted != "" {
			return name != hinted || !slices.Contains(theirs, name)
		}
		return squash(name) != squash(ownName(d.parent))+"id" || !slices.Contains(theirs, name)
	})
	if len(named) != 1 {
		return ""
	}
	return named[0]
}

// keyPaths finds members of an item by their names, at the top or one level down. It
// returns their paths, and the names that it did not find.
func keyPaths(item *smithy.Shape, names []string) (paths, missing []string) {
	for _, name := range names {
		path := like(memberNames(item), name)
		if path == "" {
			path = oneBelow(item, name)
		}
		if path == "" {
			missing = append(missing, name)
			continue
		}
		paths = append(paths, path)
	}
	return paths, missing
}

// oneBelow returns the path of the one member of a name that is one level down in an item,
// or empty text for none and for several.
func oneBelow(item *smithy.Shape, name string) string {
	var found []string
	for _, member := range item.Members {
		if inner := like(memberNames(member.Shape), name); inner != "" {
			found = append(found, join(member.Name, inner))
		}
	}
	if len(found) != 1 {
		return ""
	}
	return found[0]
}

// compareWithDelete holds a key against AWS's delete call, which takes all that tells the
// resource apart. An input of it that the key lacks joins the key where the item has a
// member of that name, and is a miss where not. Where one joins, the call names the resource
// in more than one way, so a part of the key that it does not require can be absent from an
// item.
func (g *generator) compareWithDelete(d *draft, rule *plan.ResourceId, namesParent []string) {
	operation := g.deleteOf(d)
	if operation == nil {
		d.keyCheck = "no single delete call found"
		return
	}
	d.keyCheck = operation.Name
	var have []string
	for _, name := range slices.Concat(rule.Key, namesParent) {
		have = append(have, squash(lastName(name)))
	}
	var extra, optional []string
	for _, member := range operation.Input.Members {
		name := squash(member.Name)
		if !member.Required {
			optional = append(optional, name)
		}
		known := slices.Contains(have, name) || slices.Contains(have, squash(singular(member.Name)))
		if !known && !notOfTheResource(name) {
			extra = append(extra, member.Name)
		}
	}
	slices.Sort(extra)
	added, missing := keyPaths(d.item, extra)
	rule.Key = append(rule.Key, added...)
	if len(added) > 0 {
		rule.MayBeAbsent = slices.DeleteFunc(slices.Clone(rule.Key), func(path string) bool { return !slices.Contains(optional, squash(lastName(path))) })
	}
	if len(missing) > 0 {
		d.miss("ResourceId: the delete call " + operation.Name + " also takes " + strings.Join(missing, ", "))
	}
}

// notOfTheResource reports whether an input of a delete call, by its squashed name, says how
// to make the call and not which resource it is about.
func notOfTheResource(name string) bool {
	return name == "dryrun" || name == "clienttoken" || name == "revisionid"
}

// deleteOf returns the one operation of the type's delete handler that removes the
// resource, or nil.
func (g *generator) deleteOf(d *draft) *smithy.Operation {
	var found *smithy.Operation
	for _, action := range d.schema.Handlers["delete"] {
		prefix, _, _ := strings.Cut(strings.ToLower(action), ":")
		if strings.Contains(action, "*") || prefix != d.prefix {
			continue
		}
		for _, operation := range g.catalog.allowedBy(action) {
			if !removes(operation) || operation == found {
				continue
			}
			if found != nil {
				return nil
			}
			found = operation
		}
	}
	return found
}

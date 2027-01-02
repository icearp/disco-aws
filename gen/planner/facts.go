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

// planReads plans the calls that read one resource. For a child, only names the operations
// that are its own, and no other is planned. A read can need what an earlier one lists, so
// the rules go round until no further read is bound.
func (g *generator) planReads(d *draft, only []string) {
	var waiting []*smithy.Operation
	for _, operation := range g.readOperations(d, "read") {
		if operation.Name == d.lister.Name || (only != nil && !slices.Contains(only, operation.Name)) {
			continue
		}
		operation = g.atHome(d, operation)
		if len(required(operation)) == 0 && !g.optionallyNames(d, operation) {
			d.leaveOut(d.prefix+":"+operation.Name, "takes no identifier")
			continue
		}
		waiting = append(waiting, operation)
	}
	for bound := true; bound; {
		bound = false
		waiting = slices.DeleteFunc(waiting, func(operation *smithy.Operation) bool {
			done := g.planRead(d, operation)
			bound = bound || done
			return done
		})
	}
	for _, operation := range waiting {
		g.missInputs(d, operation)
	}
}

// missInputs notes a miss for a read that has required inputs with nothing to fill them.
func (g *generator) missInputs(d *draft, operation *smithy.Operation) {
	var unbound []string
	for _, name := range required(operation) {
		if g.bindRead(d, operation, name) == nil {
			unbound = append(unbound, name)
		}
	}
	d.miss("read input " + operation.Name + "." + strings.Join(unbound, ", ") + ": no member of that name")
}

// optionallyNames reports whether a read that requires no input is one of a single resource
// of the type, and can name it all the same. IAM's GetUser is one: with no name it returns the
// user who asks.
func (g *generator) optionallyNames(d *draft, operation *smithy.Operation) bool {
	if squash(noun(operation)) != squash(ownName(d.Type)) || len(lists(operation)) > 0 {
		return false
	}
	inputs := map[string]plan.Binding{}
	g.bindOptional(d, operation, inputs)
	return namesItem(d, inputs)
}

// planRead adds a read to the plan, and reports whether each of its required inputs could
// be bound.
func (g *generator) planRead(d *draft, operation *smithy.Operation) bool {
	inputs := map[string]plan.Binding{}
	for _, name := range required(operation) {
		binding := g.bindRead(d, operation, name)
		if binding == nil {
			return false
		}
		inputs[name] = *binding
	}
	g.nameTheItem(d, operation, inputs)
	g.notePatterns(d, operation, inputs)
	call := g.call(operation)
	call.Inputs = inputs
	if with, has := hints.Lookup[string](g.hints, hints.AskedOnlyWith, call.Action); has {
		g.checkMembers(d, hints.AskedOnlyWith, memberNames(d.item), []string{with})
		call.AskedOnlyWith = with
	}
	d.Reads = append(d.Reads, call)
	return true
}

// ownReadLast moves the read that is named after the type behind the others, unless one of them
// takes values from it. AWS answers it for every resource that is there, so it shows that what
// an earlier read did not find is a setting that the resource does not have.
func ownReadLast(d *draft) {
	at := slices.IndexFunc(d.Reads, func(read plan.Call) bool {
		return squash(listVerb.ReplaceAllString(read.Operation, "")) == squash(ownName(d.Type))
	})
	if at < 0 || slices.ContainsFunc(d.Reads, func(read plan.Call) bool { return takesFrom(read, d.Reads[at].Operation) }) {
		return
	}
	own := d.Reads[at]
	d.Reads = append(slices.Delete(d.Reads, at, at+1), own)
}

// takesFrom reports whether a read takes a value from the answer of an operation.
func takesFrom(read plan.Call, operation string) bool {
	for _, binding := range read.Inputs {
		if binding.From == plan.FromRead && binding.Operation == operation {
			return true
		}
	}
	return false
}

// atHome returns the operation of the same name in the API model that has the type's list
// call, where it has one. API models that share an IAM prefix can share an operation name,
// and each then refuses the other's resources.
func (g *generator) atHome(d *draft, operation *smithy.Operation) *smithy.Operation {
	home := g.catalog.in(d.lister.Service, operation.Name)
	if home == nil {
		return operation
	}
	g.allow(home, g.actionOf[operation])
	return home
}

// callsOfNoOther returns the operations of a type under several parents that no other plan
// makes. It leaves out those of a type that is the same resource: they return what the list
// call returns.
func (g *generator) callsOfNoOther(d *draft) []string {
	made, repeats := g.madeByOthers(d), g.repeatsOf(d)
	own := []string{}
	for _, name := range g.callsOfPart(d) {
		if !repeats[name] && !made[name] {
			own = append(own, name)
		}
		if repeats[name] && name != d.lister.Name {
			action := g.actionOf[g.catalog.byPrefix[d.prefix][strings.ToLower(name)]]
			d.leaveOut(action, "returns the same resource as the list call")
			// The type's read handler names the action, and AWS can require it for the call
			// that is made. Measured on December 4, 2026: Lambda's GetResourcePolicy on a
			// function is refused without lambda:GetPolicy.
			d.MoreActions = append(d.MoreActions, action)
		}
	}
	return own
}

// madeByOthers returns the operations of the service that the plans of other types call.
func (g *generator) madeByOthers(d *draft) map[string]bool {
	made := map[string]bool{}
	for other := range g.ordered() {
		if other == d || !other.listed() || other.gap != "" || other.prefix != d.prefix {
			continue
		}
		for _, name := range other.operations() {
			made[name] = true
		}
	}
	return made
}

// repeatsOf returns the operations of the types that are the same resource as a type.
func (g *generator) repeatsOf(d *draft) map[string]bool {
	repeats := map[string]bool{}
	for other := range g.ordered() {
		if !other.sameResource || other.partOf != d.Type {
			continue
		}
		for _, name := range other.partCalls {
			repeats[name] = true
		}
	}
	return repeats
}

// place is a member of what a plan's calls return.
type place struct {
	path  string
	shape *smithy.Shape
}

// places returns the members that a rule for a fact looks at: those of the listed item, and
// those of each read's answer and of the structures in it.
func (g *generator) places(d *draft) []place {
	var found []place
	for _, member := range d.item.Members {
		found = append(found, place{member.Name, member.Shape})
	}
	for _, read := range d.Reads {
		for _, member := range g.catalog.in(read.Service, read.Operation).Output.Members {
			at := join(read.Operation, member.Name)
			found = append(found, place{at, member.Shape})
			for _, inner := range member.Shape.Members {
				found = append(found, place{join(at, inner.Name), inner.Shape})
			}
		}
	}
	return found
}

// planFacts finds where a record's facts are: its tags, name, zone, time of creation, unique
// ID and owner, and its scope.
func (g *generator) planFacts(d *draft) {
	places := g.places(d)
	g.planTags(d, places)
	ownReadLast(d)
	d.Name = nameOf(d)
	d.Zones = slices.Sorted(slices.Values(zonePaths(d.item, "", nil)))
	for _, at := range places {
		if at.shape.Kind == smithy.Timestamp && createdName.MatchString(lastName(at.path)) {
			d.CreatedTime = at.path
			break
		}
	}
	if unstable, _ := hints.Lookup[bool](g.hints, hints.UnstableCreationTime, d.Type); unstable {
		d.CreatedTime = ""
	}
	d.UniqueId = g.uniqueId(d)
	d.Volatile, d.Ordered = g.volatile(d), g.hintedPaths(d, hints.Ordered)
	d.Owner = like(memberNames(d.item), "OwnerId")
	g.planOwnerInArn(d)
	d.Global = slices.Contains(g.global, d.prefix)
	if region, has := hints.Lookup[string](g.hints, hints.CallRegion, d.Type); has {
		if !slices.Contains(g.regions, region) {
			g.fail(fmt.Errorf("%w: the hint %s for %s names the Region %s, which the SDK's endpoints do not have", ErrHint, hints.CallRegion, d.Type, region))
		}
		d.CallRegion, d.Global = region, true
	}
}

// planTags finds the resource's own tags. A read's answer comes before the listed item, because
// an item's member for tags can stay empty: the documentation of IAM's list calls says that
// they return no tags, and no published file says it in a form to be read. So where only the
// item has the member, the call for the tags alone is planned as well, if there is one.
func (g *generator) planTags(d *draft, places []place) {
	inItem, inRead := tagsIn(places)
	if inRead == "" && inItem != "" {
		g.planTagCall(d)
		_, inRead = tagsIn(g.places(d))
	}
	d.Tags = cmp.Or(inRead, inItem)
	if d.Tags == "" && d.schema.Taggable {
		d.miss("Tags: the schema says that the type has tags, and nothing that is read has them")
	}
}

// tagsIn returns the first place in the listed item, and the first in the answer of a read,
// that has tags. The shape alone is not enough: environment variables are a map of text too.
func tagsIn(places []place) (inItem, inRead string) {
	for _, at := range places {
		if !isTags(at.shape) || !strings.HasPrefix(strings.ToLower(lastName(at.path)), "tag") {
			continue
		}
		if strings.Contains(at.path, ".") {
			inRead = cmp.Or(inRead, at.path)
		} else {
			inItem = cmp.Or(inItem, at.path)
		}
	}
	return inItem, inRead
}

// planTagCall plans the type's own call for tags, where it has one. The call is named after the
// type or after the end of its name: ListMFADeviceTags for a VirtualMFADevice. A call that
// requires no input lists the tags of everything. One of several, and one whose inputs the
// resource does not fill, are misses: the item's own tags can be empty with no error.
func (g *generator) planTagCall(d *draft) {
	own := slices.DeleteFunc(g.catalog.matching(d.prefix, "list?*tags"), func(o *smithy.Operation) bool {
		kind := strings.TrimSuffix(squash(noun(o)), "tags")
		return !strings.HasSuffix(squash(ownName(d.Type)), kind) || len(required(o)) == 0
	})
	own = g.withoutDenied(d, own)
	if len(own) > 1 {
		d.miss("Tags: " + own[0].Name + " and " + own[1].Name + " can both list the tags of the type")
		return
	}
	for _, operation := range own {
		g.allowByName(d, operation)
		if !g.planRead(d, operation) {
			d.miss("Tags: " + operation.Name + " lists the tags of the type, and nothing gives its inputs")
		}
	}
}

// isTags reports whether a shape is like that of tags: a list of structures that each hold a
// key and a value, or a map of text.
func isTags(shape *smithy.Shape) bool {
	if shape.Kind == smithy.Map {
		return shape.Key.Kind == smithy.String && shape.Value.Kind == smithy.String
	}
	if shape.Kind != smithy.List || len(shape.Element.Members) != 2 {
		return false
	}
	names := memberNames(shape.Element)
	return slices.ContainsFunc(names, plan.IsTagKey) && slices.ContainsFunc(names, plan.IsTagValue)
}

// nameOf returns where a resource's name comes from: the item's text member Name, else the
// one named after the type with Name after it, else the one named so after what the list
// call lists, else the tag Name.
func nameOf(d *draft) plan.Name {
	for _, wanted := range []string{"Name", squash(ownName(d.Type)) + "name", listedNoun(d.lister) + "name"} {
		for _, member := range d.item.Members {
			if member.Shape.Kind == smithy.String && (member.Name == wanted || squash(member.Name) == wanted) {
				return plan.Name{Path: member.Name}
			}
		}
	}
	if d.Tags != "" {
		return plan.Name{Tag: "Name"}
	}
	return plan.Name{}
}

// zonePaths returns the paths of the members that can name an item's availability zone: text,
// or a list of text, outside every list of items.
func zonePaths(shape *smithy.Shape, below string, within []*smithy.Shape) []string {
	var paths []string
	for _, member := range shape.Members {
		at, inner := join(below, member.Name), member.Shape
		switch {
		case zoneName.MatchString(member.Name):
			if inner.Kind == smithy.String || (inner.Kind == smithy.List && inner.Element.Kind == smithy.String) {
				paths = append(paths, at)
			}
		case inner.Kind == smithy.Structure && !slices.Contains(within, inner):
			paths = append(paths, zonePaths(inner, at, append(slices.Clone(within), inner))...)
		}
	}
	return paths
}

// uniqueId returns the member that holds the ID which AWS gives to one resource only: a member
// named after the type, or after what the list call lists, with Id or ResourceId after it. It
// can be a part of the ResourceId, as a VpcId is, and other resources then name the resource
// by it. Else it is the ID that the ARN is made of, as the AllocationId of an Elastic IP. A
// derived ResourceId means that AWS gives the resource no ID.
func (g *generator) uniqueId(d *draft) string {
	if hinted, has := hints.Lookup[string](g.hints, hints.UniqueIdField, d.Type); has {
		g.checkMembers(d, hints.UniqueIdField, memberNames(d.item), []string{hinted})
		return hinted
	}
	if d.ResourceId.Rule == plan.Derived {
		return ""
	}
	var found []string
	for _, name := range memberNames(d.item) {
		for _, ending := range []string{"ResourceId", "Id"} {
			subject, has := strings.CutSuffix(name, ending)
			isOwn := squash(subject) == squash(ownName(d.Type)) || squash(subject) == listedNoun(d.lister)
			if has && isOwn && !slices.Contains(found, name) {
				found = append(found, name)
			}
		}
	}
	if len(found) == 0 {
		return idInArn(d)
	}
	if len(found) > 1 {
		return ""
	}
	return found[0]
}

// idInArn returns the member that alone fills the ARN format of a type, where it is named as an
// ID: nothing else tells the resources apart.
func idInArn(d *draft) string {
	if d.ResourceId.Rule != plan.Format || len(d.ResourceId.Parts) != 1 {
		return ""
	}
	for _, member := range d.ResourceId.Parts {
		if strings.HasSuffix(member, "Id") {
			return member
		}
	}
	return ""
}

// volatile returns the paths that change while the resource stays the same: those that hints
// name, and each member that says when something was last used. The list call of a parent's own
// API model can spell a hinted member another way, as revisionId for RevisionId, and that
// spelling is added.
func (g *generator) volatile(d *draft) []string {
	hinted := g.hintedPaths(d, hints.Volatile)
	paths := slices.Concat(hinted, lastUsed(d.item, "", nil))
	for _, read := range d.Reads {
		paths = append(paths, lastUsed(g.catalog.in(read.Service, read.Operation).Output, read.Operation, nil)...)
	}
	for _, name := range g.membersUnderParents(d) {
		if spelled := like(hinted, name); spelled != "" {
			paths = append(paths, name)
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(paths)))
}

// lastUsed returns the paths of the members that say when something was last used, as
// RoleLastUsed. AWS writes them, and a use is no change of the resource.
func lastUsed(shape *smithy.Shape, below string, within []*smithy.Shape) []string {
	if slices.Contains(within, shape) {
		return nil
	}
	within = append(slices.Clone(within), shape)
	if shape.Kind == smithy.List {
		return lastUsed(shape.Element, below+"[*]", within)
	}
	var paths []string
	for _, member := range shape.Members {
		at := join(below, member.Name)
		if strings.Contains(member.Name, "LastUsed") {
			paths = append(paths, at)
			continue
		}
		paths = append(paths, lastUsed(member.Shape, at, within)...)
	}
	return paths
}

// hintedPaths returns the paths that a hint gives, each at every place that has it: in the
// listed item, in the answer of a read, and in a structure of that answer.
func (g *generator) hintedPaths(d *draft, kind hints.Kind) []string {
	places := []place{{"", d.item}}
	for _, read := range d.Reads {
		answer := g.catalog.in(read.Service, read.Operation).Output
		places = append(places, place{read.Operation, answer})
		for _, member := range answer.Members {
			places = append(places, place{join(read.Operation, member.Name), member.Shape})
		}
	}
	hinted, _ := hints.Lookup[[]string](g.hints, kind, d.Type)
	var paths []string
	for _, path := range hinted {
		before := len(paths)
		for _, at := range places {
			if hasPath(at.shape, path) {
				paths = append(paths, join(at.path, path))
			}
		}
		if len(paths) == before {
			g.fail(fmt.Errorf("%w: the hint %s for %s names %s, which nothing that is read has", ErrHint, kind, d.Type, path))
		}
	}
	return slices.Sorted(slices.Values(paths))
}

// membersUnderParents returns the names of the members of the items that the parents' own
// list calls give.
func (g *generator) membersUnderParents(d *draft) []string {
	var names []string
	for _, input := range d.List.Inputs {
		for _, parent := range input.Parents {
			if parent.Call == nil {
				continue
			}
			answer := g.catalog.in(parent.Call.Service, parent.Call.Operation).Output
			names = append(names, memberNames(smithy.ItemShape(answer, parent.Call.Items))...)
		}
	}
	return names
}

// planOwnerInArn notes a type whose ARN names the owner, which a hint says.
func (g *generator) planOwnerInArn(d *draft) {
	says, _ := hints.Lookup[bool](g.hints, hints.OwnerInArn, d.Type)
	if says && (d.Owner != "" || d.ResourceId.Rule != plan.Member) {
		g.fail(fmt.Errorf("%w: the hint %s for %s: the listed item has a member for the owner, or its ARN is no member of it", ErrHint, hints.OwnerInArn, d.Type))
	}
	d.OwnerInArn = says
}

// planById says how to read an item that another record names and that the list call leaves
// out. It holds where hints keep the list call to the account's own items with fixed values,
// the ResourceId is built from one member of the item, and the list call takes a list of text
// named after that member with an s after it.
func planById(d *draft) {
	for _, binding := range d.List.Inputs {
		if binding.From != plan.FromValue {
			return
		}
	}
	members := map[string]bool{}
	for _, member := range d.ResourceId.Parts {
		members[member] = true
	}
	if len(d.List.Inputs) == 0 || len(members) != 1 {
		return
	}
	member := sortedKeys(members)[0]
	input, has := d.lister.Input.Member(member + "s")
	if has && input.Shape.Kind == smithy.List && input.Shape.Element.Kind == smithy.String {
		d.List.ById = &plan.ById{Input: input.Name, Member: member}
	}
}

// mostInAPage is the largest page that a list call asks for. The API model gives larger ones
// for most calls, and AWS refuses them for some. Measured on December 26, 2026: 13 list calls of
// EC2 whose model says 1000 answer InvalidMaxResults or InvalidParameterValue to it, with a limit
// of 100, 200 or 255 in the message.
const mostInAPage = 100

// planPageSize asks for a page size where the API model has one. EC2 gives everything in one
// answer to some calls that ask for none, and DescribeVpcBlockPublicAccessExclusions answers only
// a call that asks: without a page size or IDs, its error is MissingParameter, as measured on
// December 26, 2026. Where the model names no member for the size, the member MaxResults is it.
func planPageSize(d *draft) {
	name := cmp.Or(d.lister.SizeInput, "MaxResults")
	size, has := d.lister.Input.Member(name)
	if has && size.Shape.Max > 0 {
		d.List.PageSize = &plan.PageSize{Input: name, Size: min(size.Shape.Max, mostInAPage)}
	}
}

// planNamedBy lists, for each read by ID, the types whose resources can name an item: those
// with a text member of the ID's name anywhere in the listed item or in the answer of a read.
func (g *generator) planNamedBy() {
	for d := range g.ordered() {
		if !d.listed() || d.List.ById == nil {
			continue
		}
		for other := range g.ordered() {
			if other != d && other.listed() && g.canName(other, d.List.ById.Member) {
				d.List.ById.NamedBy = append(d.List.ById.NamedBy, other.Type)
			}
		}
	}
}

// canName reports whether a type's resources can hold a text member of a name.
func (g *generator) canName(d *draft, name string) bool {
	if holdsText(d.item, name, map[*smithy.Shape]bool{}) {
		return true
	}
	return slices.ContainsFunc(d.Reads, func(read plan.Call) bool {
		return holdsText(g.catalog.in(read.Service, read.Operation).Output, name, map[*smithy.Shape]bool{})
	})
}

// holdsText reports whether a shape holds a text member of a name at any depth. It leaves
// out the shapes it has seen, because a shape can hold itself.
func holdsText(shape *smithy.Shape, name string, seen map[*smithy.Shape]bool) bool {
	if shape == nil || seen[shape] {
		return false
	}
	seen[shape] = true
	for _, member := range shape.Members {
		if member.Name == name && member.Shape.Kind == smithy.String {
			return true
		}
		if holdsText(member.Shape, name, seen) {
			return true
		}
	}
	return holdsText(shape.Element, name, seen) || holdsText(shape.Value, name, seen)
}

// documentPaths returns the paths in an answer of text that can hold a JSON document. The API
// models of AWS do not mark such text, so the member's name decides: it ends in Policy or in
// Document. Whether a value holds a document is only known when it is read. The metadata of a
// SAML provider, for one, is a document of XML.
func documentPaths(shape *smithy.Shape, at string, within []*smithy.Shape) []string {
	if slices.Contains(within, shape) {
		return nil
	}
	within = append(slices.Clone(within), shape)
	var paths []string
	for _, member := range shape.Members {
		path := join(at, member.Name)
		if member.Shape.Kind == smithy.String && member.Shape.Enum == nil && documentName.MatchString(member.Name) {
			paths = append(paths, path)
		}
		paths = append(paths, documentPaths(member.Shape, path, within)...)
	}
	if shape.Element != nil {
		paths = append(paths, documentPaths(shape.Element, at+"[*]", within)...)
	}
	return paths
}

// secretPaths returns the paths in an answer whose shape the API model marks sensitive. It
// goes into no shape that it is inside of, because a shape can hold itself.
func secretPaths(shape *smithy.Shape, at string, within []*smithy.Shape) []string {
	if shape.Sensitive {
		return []string{at}
	}
	if slices.Contains(within, shape) {
		return nil
	}
	within = append(slices.Clone(within), shape)
	var paths []string
	for _, member := range shape.Members {
		paths = append(paths, secretPaths(member.Shape, join(at, member.Name), within)...)
	}
	if shape.Element != nil {
		paths = append(paths, secretPaths(shape.Element, at+"[*]", within)...)
	}
	if shape.Value != nil {
		paths = append(paths, secretPaths(shape.Value, at+".*", within)...)
	}
	return paths
}

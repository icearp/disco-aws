package planner

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/icearp/disco-aws/gen/hints"
	"github.com/icearp/disco-aws/gen/smithy"
	"github.com/icearp/disco-aws/internal/plan"
)

// The facts of a scan unit that an input can take.
const (
	unitAccount = "Account"
	unitRegion  = "Region"
)

// The parts of an ARN format that the scan unit gives.
func fromUnit(part string) bool {
	return part == "Partition" || part == unitRegion || part == unitAccount
}

// accountInput reports whether an input takes the number of the scanned account.
func accountInput(name string) bool {
	return strings.EqualFold(name, "AccountId")
}

// bindList says where each required input of a type's list call comes from. A hinted input
// comes first, required or not.
func (g *generator) bindList(d *draft) {
	d.List.Inputs = g.hintedInputs(d)
	for _, name := range required(d.lister) {
		if _, has := d.List.Inputs[name]; has {
			continue
		}
		if binding := g.bindListInput(d, name); binding != nil {
			d.List.Inputs[name] = *binding
		}
	}
}

// hintedInputs returns the inputs of a type's list call that hints give.
func (g *generator) hintedInputs(d *draft) map[string]plan.Binding {
	inputs := map[string]plan.Binding{}
	sets, _ := hints.Lookup[hints.InputSets](g.hints, hints.ListInputValue, d.Type)
	for _, name := range inputsOf(sets) {
		inputs[name] = plan.Binding{From: plan.FromValue, Values: valuesOf(sets, name)}
		if len(sets) > 1 {
			inputs[name] = plan.Binding{From: plan.FromEachSet, Values: valuesOf(sets, name)}
		}
	}
	facts, _ := hints.Lookup[map[string]string](g.hints, hints.ListInputFromScanUnit, d.Type)
	for name, fact := range facts {
		if !fromUnit(fact) {
			g.fail(fmt.Errorf("%w: the hint %s for %s asks for the scan unit's %s, which it does not have", ErrHint, hints.ListInputFromScanUnit, d.Type, fact))
		}
		inputs[name] = plan.Binding{From: plan.FromScanUnit, Path: fact}
	}
	sources, _ := hints.Lookup[map[string]hints.Source](g.hints, hints.ListInputFromCall, d.Type)
	for name, source := range sources {
		if call := g.supplier(d, source); call != nil {
			inputs[name] = plan.Binding{From: plan.FromCall, Call: call, Path: source.Path}
		}
	}
	for _, name := range sortedKeys(inputs) {
		if _, has := d.lister.Input.Member(name); !has {
			g.fail(fmt.Errorf("%w: a hint gives %s an input %s of %s, which that operation does not have", ErrHint, d.Type, name, d.lister.Name))
		}
	}
	return inputs
}

// inputsOf returns the names of the inputs that some sets of values hold, in order.
func inputsOf(sets hints.InputSets) []string {
	names := map[string]bool{}
	for _, set := range sets {
		for name := range set {
			names[name] = true
		}
	}
	return sortedKeys(names)
}

// valuesOf returns the value of an input in each set, and null for a set without it.
func valuesOf(sets hints.InputSets, name string) []jsontext.Value {
	values := make([]jsontext.Value, 0, len(sets))
	for _, set := range sets {
		value, has := set[name]
		if !has {
			value = jsontext.Value("null")
		}
		values = append(values, value)
	}
	return values
}

// supplier returns the list call of the type's service that a hint takes a value from, for a
// value that no type lists, such as the name of a Lambda layer.
func (g *generator) supplier(d *draft, source hints.Source) *plan.List {
	operation := g.catalog.byPrefix[d.prefix][strings.ToLower(source.Operation)]
	if operation == nil || len(required(operation)) > 0 {
		g.fail(fmt.Errorf("%w: the hint %s for %s names %s, which is no operation that lists without an input", ErrHint, hints.ListInputFromCall, d.Type, source.Operation))
		return nil
	}
	items := d.itemsPath(operation)
	if _, has := smithy.ItemShape(operation.Output, items).Member(source.Path); !has {
		g.fail(fmt.Errorf("%w: the hint %s for %s names the member %s, which no item of %s has", ErrHint, hints.ListInputFromCall, d.Type, source.Path, source.Operation))
		return nil
	}
	g.allowByName(d, operation)
	return &plan.List{Call: g.call(operation), Items: items}
}

// bindListInput says where one required input of a type's list call comes from. It returns
// nil, with a miss or a known gap, where no rule finds it.
func (g *generator) bindListInput(d *draft, name string) *plan.Binding {
	if values := inputShape(d.lister, name).Enum; len(values) > 0 {
		return &plan.Binding{From: plan.FromEachValue, Values: texts(values)}
	}
	if accountInput(name) {
		return &plan.Binding{From: plan.FromScanUnit, Path: unitAccount}
	}
	if binding := g.oneParent(d, name); binding != nil {
		return binding
	}
	if binding := g.anyParent(d, name); binding != nil {
		return binding
	}
	if services := g.outsideServices(d); services != "" {
		d.gap = "the list call " + d.lister.Name + " is about a resource of " + services + ", a service that is not scanned"
		return nil
	}
	d.miss("list input " + d.lister.Name + "." + name + ": no parent type found")
	return nil
}

// texts returns texts as JSON values.
func texts(values []string) []jsontext.Value {
	list := make([]jsontext.Value, 0, len(values))
	for _, value := range values {
		text, err := json.Marshal(value)
		if err != nil {
			panic(fmt.Sprintf("the text %q as JSON: %v", value, err))
		}
		list = append(list, text)
	}
	return list
}

// oneParent finds the one type whose listed items have the value that a list input names.
//
// The candidates are the types that the call acts on, as the Service Reference has them.
// Only where it names no planned type does the input's own name choose. A type whose items
// have the value comes first. Where none does, it is a type that was itself listed with the
// value, as a layer version is with its layer's name.
func (g *generator) oneParent(d *draft, name string) *plan.Binding {
	var actsOn []string
	if d.parent == "" {
		actsOn = g.actsOn(d)
	}
	field, _ := g.otherName(d, name)
	if field == "" {
		field = name
	}
	var holders, listedWith []plan.Binding
	for other := range g.ordered() {
		if other == d || !other.started() || namespace(other.Type) != namespace(d.Type) || !g.canBeParent(d, other, actsOn, name) {
			continue
		}
		members := memberNames(other.item)
		path := like(members, field)
		if path == "" {
			path = like(members, withoutNoun(other.Type, name))
		}
		if path != "" {
			holders = append(holders, plan.Binding{From: plan.FromParent, Type: other.Type, Path: path})
		} else if slices.Contains(required(other.lister), name) {
			listedWith = append(listedWith, plan.Binding{From: plan.FromParent, Type: other.Type, Parameter: name})
		}
	}
	if len(holders) == 0 {
		holders = listedWith
	}
	if len(holders) != 1 {
		return nil
	}
	return &holders[0]
}

// canBeParent reports whether a type may have the value of a list input: the parent that is
// known, or one of the types that the call acts on, or one that the input is named after.
func (g *generator) canBeParent(d, other *draft, actsOn []string, input string) bool {
	switch {
	case d.parent != "":
		return other.Type == d.parent
	case len(actsOn) > 0:
		return slices.Contains(actsOn, other.Type)
	default:
		return strings.HasPrefix(squash(input), squash(ownName(other.Type)))
	}
}

// actsOn returns the listed types whose resources a type's list call acts on, as the IAM
// Service Reference has them.
func (g *generator) actsOn(d *draft) []string {
	resources := g.catalog.resourcesOf(g.actionOf[d.lister])
	var found []string
	for other := range g.ordered() {
		if other == d || !other.listed() || other.prefix != d.prefix {
			continue
		}
		if slices.ContainsFunc(g.resourceNames(other), func(name string) bool { return slices.Contains(resources, name) }) {
			found = append(found, other.Type)
		}
	}
	return found
}

// anyParent binds a list input to the resources that the call acts on, which can be of
// several types. Each resource still has one parent. The input takes the parent's member of
// the same name, or the parent's ResourceId for an input that is an ARN.
func (g *generator) anyParent(d *draft, name string) *plan.Binding {
	var parents []plan.Parent
	for _, typeName := range append(g.actsOn(d), g.moreParents(d, name)...) {
		parent := plan.Parent{Type: typeName, Path: like(memberNames(g.drafts[typeName].item), name)}
		if parent.Path == "" && !strings.HasSuffix(strings.ToLower(name), "arn") {
			// Without this type, the resources under it would be left out in silence.
			return nil
		}
		if call, input := g.parentsOwnCall(d, typeName, name); call != nil {
			parent.Call, parent.Input = call, input
		}
		parents = append(parents, parent)
	}
	if len(parents) == 0 {
		return nil
	}
	return &plan.Binding{From: plan.FromParents, Parents: parents}
}

// moreParents returns the hinted parents that the Service Reference does not have for the
// call.
func (g *generator) moreParents(d *draft, name string) []string {
	hinted, _ := hints.Lookup[[]string](g.hints, hints.MoreParents, d.Type+":"+name)
	return slices.DeleteFunc(hinted, func(typeName string) bool {
		if other := g.drafts[typeName]; other != nil && other.listed() {
			return false
		}
		g.fail(fmt.Errorf("%w: the hint %s for %s:%s names %s, which the generator does not plan as a listed type", ErrHint, hints.MoreParents, d.Type, name, typeName))
		return true
	})
}

// parentsOwnCall returns the operation of the same name in the API model that lists the
// parent, where that is another model than the type's own, with the input that takes the
// parent. API models that share an IAM prefix can share an operation name, and each then
// refuses the other's resources.
func (g *generator) parentsOwnCall(d *draft, parentType, input string) (*plan.List, string) {
	home := g.catalog.in(g.drafts[parentType].lister.Service, d.lister.Name)
	if home == nil || home.Service == d.lister.Service {
		return nil, ""
	}
	needs := required(home)
	if len(needs) != 1 || !strings.EqualFold(needs[0], input) {
		d.miss("list call " + d.lister.Name + " under " + parentType + ": the operation of that name in " + home.Service + " needs other inputs than " + input)
		return nil, ""
	}
	g.allow(home, g.actionOf[d.lister])
	return &plan.List{Call: g.call(home), Items: d.itemsPath(home)}, needs[0]
}

// outsideServices names the services of the resources that a type's list call is about,
// where none of them is scanned. An ARN format has the service of its resource.
func (g *generator) outsideServices(d *draft) string {
	services := map[string]bool{}
	for _, resource := range g.catalog.resourcesOf(g.actionOf[d.lister]) {
		for _, format := range g.catalog.formats[d.prefix][resource] {
			services[strings.Split(format, ":")[2]] = true
		}
	}
	for _, service := range g.scope {
		if services[service.Prefix] {
			return ""
		}
	}
	return strings.Join(sortedKeys(services), ", ")
}

// bindRead says where one required input of a read comes from. It returns nil where no rule
// finds it.
func (g *generator) bindRead(d *draft, operation *smithy.Operation, name string) *plan.Binding {
	if values := inputShape(operation, name).Enum; len(values) > 0 {
		return g.eachValue(d, operation, name, values)
	}
	if binding, has := d.List.Inputs[name]; has {
		return &binding
	}
	if accountInput(name) {
		return &plan.Binding{From: plan.FromScanUnit, Path: unitAccount}
	}
	if path := g.memberFor(d, name); path != "" {
		return &plan.Binding{From: plan.FromItem, Path: path}
	}
	hasArn := d.identified() && d.ResourceId.Rule != plan.Derived
	if hasArn && takesAnyArn(name) {
		return &plan.Binding{From: plan.FromResourceId}
	}
	if d.item.Kind != smithy.Structure {
		return &plan.Binding{From: plan.FromItem}
	}
	if path := like(memberNames(d.item), withoutNoun(d.Type, name)); path != "" {
		return &plan.Binding{From: plan.FromItem, Path: path}
	}
	if hasArn && g.takesOwnArn(d, operation, name) {
		return &plan.Binding{From: plan.FromResourceId}
	}
	return g.fromEarlierRead(d, operation, name)
}

// memberFor returns the member of the listed item that an input takes: the one of its name,
// or of its hinted other name.
func (g *generator) memberFor(d *draft, name string) string {
	members := memberNames(d.item)
	other, _ := g.otherName(d, name)
	if path := like(members, name); path != "" {
		return path
	}
	return like(members, other)
}

// takesAnyArn reports whether an input is named like one that takes the ARN of any resource.
func takesAnyArn(name string) bool {
	low := strings.ToLower(name)
	return low == "resource" || low == "resourcename" || strings.HasSuffix(low, "arn")
}

// eachValue binds an input to each value of its enumeration that is worth a call: one that
// is named like a member of the answer which the listed item lacks. Any other value would
// return what the list call already gave.
func (g *generator) eachValue(d *draft, operation *smithy.Operation, name string, values []string) *plan.Binding {
	answer, held := memberNames(operation.Output), memberNames(d.item)
	var kept []string
	for _, value := range values {
		call, action := "with "+name+" "+value+": ", d.prefix+":"+operation.Name
		switch {
		case like(answer, value) == "":
			d.leaveOut(action, call+"no member of the answer has that name")
		case like(held, value) != "":
			d.leaveOut(action, call+"the listed item has that member")
		default:
			kept = append(kept, value)
		}
	}
	if len(kept) == 0 {
		g.fail(fmt.Errorf("%w: %s: no value of the input %s of %s is named like a member of the answer that the listed item lacks", ErrMiss, d.Type, name, operation.Name))
	}
	return &plan.Binding{From: plan.FromEachValue, Values: texts(kept)}
}

// takesOwnArn reports whether an input names the resource itself and accepts an ARN. It is
// named after the type, or is a bare identifier such as Identifier or imageIdentifier.
func (g *generator) takesOwnArn(d *draft, operation *smithy.Operation, name string) bool {
	own, input := squash(ownName(d.Type)), squash(name)
	what, isIdentifier := strings.CutSuffix(input, "identifier")
	bare := isIdentifier && strings.HasSuffix(own, what)
	return (strings.HasPrefix(input, own) || bare) && g.acceptsArn(operation, name)
}

// acceptsArn reports whether an input accepts an ARN: its pattern in the API model says so,
// or a hint does.
func (g *generator) acceptsArn(operation *smithy.Operation, name string) bool {
	if strings.Contains(inputShape(operation, name).Pattern, "arn:") {
		return true
	}
	says, _ := hints.Lookup[bool](g.hints, hints.AcceptsArn, operation.Service+":"+operation.Name+":"+name)
	return says
}

// fromEarlierRead binds an input to what an earlier read of the plan lists: the elements of
// a list that is named like the input's plural, or a member of the elements, where the read
// returns one such element.
func (g *generator) fromEarlierRead(d *draft, operation *smithy.Operation, name string) *plan.Binding {
	for _, read := range d.Reads {
		for _, list := range lists(g.catalog.in(read.Service, read.Operation)) {
			if singular(list) == name {
				return &plan.Binding{From: plan.FromRead, Operation: read.Operation, Items: list}
			}
		}
	}
	for _, read := range d.Reads {
		earlier := g.catalog.in(read.Service, read.Operation)
		for _, list := range lists(earlier) {
			element := inOutput(earlier, list).Element
			_, has := element.Member(name)
			if has && slices.ContainsFunc(operation.Output.Members, func(m smithy.Member) bool { return m.Shape == element }) {
				return &plan.Binding{From: plan.FromRead, Operation: read.Operation, Items: list, Path: name}
			}
		}
	}
	return nil
}

// nameTheItem makes a read name the listed item where its required inputs name the parent
// alone. Such a read would give every resource under one parent the same answer: measured
// on December 4, 2026, Lambda's GetFunctionConfiguration with a function's name and no
// Qualifier returned one configuration for every version.
//
// It binds each optional input that a member of the item has. Failing that, an input that
// came from the parent takes the item's ARN member of the same noun, where it accepts one.
func (g *generator) nameTheItem(d *draft, operation *smithy.Operation, inputs map[string]plan.Binding) {
	if len(d.List.Items) == 0 || namesItem(d, inputs) {
		return
	}
	g.bindOptional(d, operation, inputs)
	if namesItem(d, inputs) {
		return
	}
	for _, name := range required(operation) {
		path := like(memberNames(d.item), namePart.ReplaceAllString(strings.ToLower(name), "")+"arn")
		if inputs[name].From == plan.FromParent && path != "" && g.acceptsArn(operation, name) {
			inputs[name] = plan.Binding{From: plan.FromItem, Path: path}
			return
		}
	}
	if !namesParent(inputs) && squash(noun(operation)) == squash(ownName(d.Type)) {
		// It names nothing at all and is about the type, so there is one resource to be about:
		// an account has one S3 Access Grants instance in a Region.
		return
	}
	d.miss("read " + operation.Name + ": no input names the listed item, so several resources would get the same answer")
}

// bindOptional binds each optional input of a read that a member of the item has.
func (g *generator) bindOptional(d *draft, operation *smithy.Operation, inputs map[string]plan.Binding) {
	needed := required(operation)
	for _, name := range memberNames(operation.Input) {
		if slices.Contains(needed, name) {
			continue
		}
		if path := g.memberFor(d, name); path != "" {
			inputs[name] = plan.Binding{From: plan.FromItem, Path: path}
		}
	}
}

// namesParent reports whether an input takes something of the parent.
func namesParent(inputs map[string]plan.Binding) bool {
	for _, binding := range inputs {
		if binding.From == plan.FromParent || binding.From == plan.FromParents || binding.From == plan.FromItem {
			return true
		}
	}
	return false
}

// namesItem reports whether an input takes something of the listed item that tells it from
// the others. An item's copy of what it was listed with, or of its parent's ID, name or ARN,
// does not. Neither does a member with few values, such as a state.
func namesItem(d *draft, inputs map[string]plan.Binding) bool {
	shared := []string{strings.ToLower(d.ResourceId.ParentMember)}
	for name := range d.List.Inputs {
		shared = append(shared, strings.ToLower(name))
	}
	for _, parent := range d.listedUnder() {
		for _, part := range []string{"id", "name", "arn"} {
			shared = append(shared, squash(ownName(parent))+part)
		}
	}
	for _, binding := range inputs {
		if binding.From == plan.FromResourceId || binding.From == plan.FromRead {
			return true
		}
		if binding.From != plan.FromItem {
			continue
		}
		member, has := d.item.Member(binding.Path)
		fewValues := has && (len(member.Shape.Enum) > 0 || member.Shape.Kind == smithy.Boolean)
		if !fewValues && !slices.Contains(shared, strings.ToLower(binding.Path)) {
			return true
		}
	}
	return false
}

// notePatterns adds, to each input that takes a member of the item, the pattern that the API
// model gives for it. AWS refuses a read whose value does not match, so the engine does not
// make it. API models are written for another kind of regular expression, so a pattern that
// Go cannot read is left out, and the read is made.
func (g *generator) notePatterns(d *draft, operation *smithy.Operation, inputs map[string]plan.Binding) {
	for _, name := range sortedKeys(inputs) {
		binding, pattern := inputs[name], inputShape(operation, name).Pattern
		if binding.From != plan.FromItem || pattern == "" {
			continue
		}
		if _, err := regexp.Compile(pattern); err != nil {
			d.unreadable = append(d.unreadable, operation.Name+"."+name)
			continue
		}
		binding.Pattern = pattern
		inputs[name] = binding
	}
}

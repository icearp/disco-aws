// Package planner is the plan stage of the generator: it applies the general rules and the
// hints to AWS's published files, and gives one plan for each resource type.
//
// A rule that cannot decide records a miss. A miss is cured by a better general rule or by a
// hint, never by code for one type.
package planner

import (
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/icearp/disco-aws/gen/hints"
	"github.com/icearp/disco-aws/gen/published"
	"github.com/icearp/disco-aws/gen/smithy"
	"github.com/icearp/disco-aws/internal/plan"
)

var (
	// ErrMiss is the error of a type for which a rule could not decide and no hint does.
	ErrMiss = errors.New("a resource type cannot be planned")

	// ErrHint is the error of a hint that does not apply, and of one that no rule asked for.
	ErrHint = errors.New("a hint does not apply")

	// ErrInputs is the error of a service for which an input is missing.
	ErrInputs = errors.New("an input is missing")
)

// Service is a service whose types are planned.
type Service struct {
	// Namespace starts the names of its CloudFormation types, as "AWS::EC2::".
	Namespace string

	// Prefix starts the names of its IAM actions, as "ec2".
	Prefix string
}

// Inputs are what the plans are made from.
type Inputs struct {
	Services   []Service
	Models     []*smithy.Model
	References []*published.Reference
	Schemas    []published.Schema

	// Regions are the names of the Regions of the partition aws.
	Regions []string

	// Global are the names of the services with one endpoint for the whole partition.
	Global []string

	Hints  []hints.Hint
	Denied []hints.Denied

	// TypeList names CloudFormation's list of resource types, and Types are all types of it, of
	// every service.
	TypeList string
	Types    []string

	// Accounts are the known AWS accounts by their ID. No plan depends on them.
	Accounts map[string]plan.Account
}

// generator holds what the rules look up while they plan.
type generator struct {
	scope   []Service
	catalog *catalog
	global  []string
	regions []string
	hints   *hints.Set
	denied  map[string]bool

	// drafts are the plans by type.
	drafts map[string]*draft

	// noHandler are the types that CloudFormation cannot list or read.
	noHandler []string

	// actionOf is the IAM action that allows an operation.
	actionOf map[*smithy.Operation]string

	// idsLeftOut are the names of members that look like an ID and lead to no planned type.
	idsLeftOut []string

	errs []error
}

// Run makes the plans and the report on them. It gives [ErrMiss] for each type that a rule
// could not decide on, [ErrHint] for each hint that does not apply or is not used, and
// [ErrInputs] for each service without an API model, an IAM Service Reference or a type. It
// then gives no plan.
func Run(in Inputs) ([]plan.Plan, Report, error) {
	g := newGenerator(in)
	if err := g.checkInputs(); err != nil {
		return nil, Report{}, err
	}
	g.plan()
	if err := g.finish(); err != nil {
		return nil, Report{}, err
	}
	var plans []plan.Plan
	for d := range g.ordered() {
		if d.listed() && d.gap == "" {
			plans = append(plans, d.Plan)
		}
	}
	return plans, g.report(in), nil
}

// newGenerator returns a generator with an empty draft for each type of the services.
func newGenerator(in Inputs) *generator {
	g := &generator{
		scope: in.Services, catalog: newCatalog(in.Models, in.References), global: in.Global, regions: in.Regions, hints: hints.NewSet(in.Hints),
		denied: map[string]bool{}, drafts: map[string]*draft{}, actionOf: map[*smithy.Operation]string{},
	}
	for _, denied := range in.Denied {
		g.denied[strings.ToLower(denied.Operation)] = true
	}
	for _, schema := range in.Schemas {
		if !schema.Readable() {
			g.noHandler = append(g.noHandler, schema.Type)
			continue
		}
		for _, service := range in.Services {
			if strings.HasPrefix(schema.Type, service.Namespace) {
				g.drafts[schema.Type] = &draft{Type: schema.Type, prefix: service.Prefix, schema: schema}
			}
		}
	}
	return g
}

// finish returns the errors of the run: those that a rule met, the types with a miss, and
// the hints that no rule asked for.
func (g *generator) finish() error {
	g.checkOrder()
	for d := range g.ordered() {
		g.checkPlan(d)
		if len(d.misses) > 0 && d.gap == "" {
			g.fail(fmt.Errorf("%w: %s: %s", ErrMiss, d.Type, strings.Join(d.misses, "; ")))
		}
	}
	for _, unused := range g.hints.Unused() {
		g.fail(fmt.Errorf("%w: no rule asked for the hint %s. Remove it", ErrHint, unused))
	}
	return errors.Join(g.errs...)
}

// checkPlan notes what is wrong with a finished plan, whichever rule did it: a parent that no
// plan lists, so that the type would have no resource, and a call that a deny-list names.
func (g *generator) checkPlan(d *draft) {
	if d.partOf != "" && !g.planned(g.recordedWith(d)) {
		d.miss("it is a part of " + d.partOf + ", which has no plan, so nothing would record it")
	}
	if !d.listed() || d.gap != "" {
		return
	}
	for _, name := range d.waitsFor() {
		if !g.planned(name) {
			d.miss("it is listed after " + name + ", which has no plan")
			break
		}
		if g.drafts[name].Global != d.Global {
			d.miss("it is listed after " + name + ". One of the two is listed once in an account and the other in each Region, and no rule says how one waits for the other")
		}
	}
	for _, call := range d.Calls() {
		if name := g.denial(d.prefix, call.Operation, call.Action); name != "" {
			d.miss("the call of " + call.Operation + " is on a deny-list, as " + name)
		}
	}
}

// planned reports whether a type has a plan.
func (g *generator) planned(name string) bool {
	d := g.drafts[name]
	return d != nil && d.listed() && d.gap == ""
}

// recordedWith returns the type whose plan records a part: what it is a part of, or what that is
// a part of in turn. It returns empty text for parts of each other.
func (g *generator) recordedWith(d *draft) string {
	seen := map[string]bool{}
	name := d.Type
	for part := d; part != nil && part.partOf != ""; part = g.drafts[name] {
		if seen[name] {
			return ""
		}
		seen[name] = true
		name = part.partOf
	}
	return name
}

// checkOrder notes each type that would wait for itself: the core lists a type after its
// parents, and after the types whose resources can name what it reads by ID.
func (g *generator) checkOrder() {
	const underWay, done = 1, 2
	state := map[string]int{}
	var visit func(d *draft)
	visit = func(d *draft) {
		state[d.Type] = underWay
		for _, name := range d.waitsFor() {
			other := g.drafts[name]
			if other != nil && state[name] == underWay {
				d.miss("it waits for " + name + ", which waits for it, so neither can be listed first")
			}
			if other != nil && state[name] == 0 {
				visit(other)
			}
		}
		state[d.Type] = done
	}
	for d := range g.ordered() {
		if state[d.Type] == 0 {
			visit(d)
		}
	}
}

// checkInputs returns an error for each service that lacks an input. Without the check, the
// service would have no plan, as if AWS had no type for it.
func (g *generator) checkInputs() error {
	var errs []error
	for _, service := range g.scope {
		if len(g.catalog.byPrefix[service.Prefix]) == 0 {
			errs = append(errs, fmt.Errorf("%w: no API model for the IAM prefix %s", ErrInputs, service.Prefix))
		}
		if len(g.catalog.formats[service.Prefix]) == 0 {
			errs = append(errs, fmt.Errorf("%w: no IAM Service Reference for %s", ErrInputs, service.Prefix))
		}
		if !slices.ContainsFunc(sortedKeys(g.drafts), func(name string) bool { return strings.HasPrefix(name, service.Namespace) }) {
			errs = append(errs, fmt.Errorf("%w: no CloudFormation schema for %s", ErrInputs, service.Namespace))
		}
	}
	return errors.Join(errs...)
}

// plan applies the rules, each to every type before the next.
func (g *generator) plan() {
	for d := range g.ordered() {
		d.lister = g.chooseList(d)
	}
	g.markParts()
	active := g.startLists()
	for _, d := range active {
		g.bindList(d)
		g.identify(d)
		planById(d)
		planPageSize(d)
	}
	// Whether a type has an ARN is known for each type before the first one is placed.
	for _, d := range active {
		if d.noArn {
			g.adopt(d)
		}
	}
	g.readEach(active)
	g.mergeSame()
	g.planNamedBy()
	g.askWhereTheParentIs()
	g.planReferences()
}

// startLists starts the list call of each type that is no part of another, and returns
// those types.
func (g *generator) startLists() []*draft {
	var active []*draft
	for d := range g.ordered() {
		if d.partOf != "" {
			continue
		}
		if d.lister == nil {
			g.readNamedAfter(d)
		}
		if d.lister != nil {
			active = append(active, d)
		}
	}
	for _, d := range active {
		g.startList(d)
	}
	return active
}

// readEach plans the reads of each type. A part, and a type that can be under several
// parents, reads only what no other plan does, so those two come last.
func (g *generator) readEach(active []*draft) {
	for _, d := range active {
		if d.partOf == "" && !d.severalParents {
			g.planReads(d, nil)
			g.planFacts(d)
		}
	}
	g.settleParts()
	for _, d := range active {
		if d.severalParents {
			g.planReads(d, g.callsOfNoOther(d))
			g.planFacts(d)
		}
	}
}

// askWhereTheParentIs gives a child the call Region of its parent.
func (g *generator) askWhereTheParentIs() {
	for d := range g.ordered() {
		if parent := g.drafts[d.parent]; parent != nil && parent.CallRegion != "" {
			d.CallRegion, d.Global = parent.CallRegion, parent.Global
		}
	}
}

// mergeSame makes one plan of the types that would list the very same resources, under a name
// after what the list call lists.
func (g *generator) mergeSame() {
	groups := map[string][]*draft{}
	for d := range g.ordered() {
		if d.listed() && d.identified() {
			key := asText([]any{d.List.Call, d.List.Items, d.ResourceId, d.parent})
			groups[key] = append(groups[key], d)
		}
	}
	renamed := map[string]string{}
	for _, key := range sortedKeys(groups) {
		group := groups[key]
		if len(group) < 2 {
			continue
		}
		name := namespace(group[0].Type) + singular(noun(group[0].lister))
		if g.drafts[name] != nil {
			group[0].miss("ResourceId: the same resource as " + group[1].Type + ", and the name " + name + " is taken")
			continue
		}
		g.drafts[name] = merge(name, group)
		for _, d := range group {
			delete(g.drafts, d.Type)
			renamed[d.Type] = name
		}
	}
	for d := range g.ordered() {
		d.rename(renamed)
	}
}

// merge returns one draft for a group of types that list the same resources. It has the reads
// and the notes of all. Any other fact has to be the same for each type.
func merge(name string, group []*draft) *draft {
	merged := *group[0]
	merged.Type, merged.Reads, merged.misses, merged.setAside, merged.denied, merged.unreadable = name, nil, nil, nil, nil, nil
	facts := asText(factsOf(group[0].Plan))
	for _, d := range group {
		if asText(factsOf(d.Plan)) != facts {
			merged.miss("the same resource as " + group[0].Type + " and as " + d.Type + ", of which other facts are known")
		}
		merged.Merges = append(merged.Merges, d.Type)
		for _, read := range d.Reads {
			if !slices.ContainsFunc(merged.Reads, func(made plan.Call) bool { return made.Operation == read.Operation }) {
				merged.Reads = append(merged.Reads, read)
			}
		}
		merged.misses = append(merged.misses, d.misses...)
		merged.setAside = append(merged.setAside, d.setAside...)
		merged.denied = append(merged.denied, d.denied...)
		merged.unreadable = append(merged.unreadable, d.unreadable...)
	}
	return &merged
}

// factsOf returns a plan without what may differ between types that are merged.
func factsOf(p plan.Plan) plan.Plan {
	p.Type, p.Reads = "", nil
	return p
}

// rename changes the names of types that a plan refers to.
func (d *draft) rename(names map[string]string) {
	to := func(name string) string { return cmp.Or(names[name], name) }
	d.partOf, d.parent = to(d.partOf), to(d.parent)
	for i, parent := range d.ResourceId.Parents {
		d.ResourceId.Parents[i] = to(parent)
	}
	d.bindings(func(binding *plan.Binding) {
		binding.Type = to(binding.Type)
		for i, parent := range binding.Parents {
			binding.Parents[i].Type = to(parent.Type)
		}
	})
}

// ordered returns the drafts there are now, in the order of their types.
func (g *generator) ordered() iter.Seq[*draft] {
	return func(yield func(*draft) bool) {
		for _, name := range sortedKeys(g.drafts) {
			if d := g.drafts[name]; d != nil && !yield(d) {
				return
			}
		}
	}
}

// fail notes an error that stops the generator when every type has been looked at.
func (g *generator) fail(err error) {
	g.errs = append(g.errs, err)
}

// allow notes the IAM action that allows an operation. The first one that is noted stays.
// CloudFormation spells some actions in other letters, as EC2:DescribeVpcs, so the spelling
// is that of the IAM Service Reference where it has the action.
func (g *generator) allow(operation *smithy.Operation, action string) {
	if _, has := g.actionOf[operation]; !has {
		g.actionOf[operation] = cmp.Or(g.catalog.actions[strings.ToLower(action)].Name, action)
	}
}

// allowByName notes the IAM action that allows an operation which no action of a handler named.
func (g *generator) allowByName(d *draft, operation *smithy.Operation) {
	actions := g.catalog.allowing(d.prefix, operation.Name)
	if len(actions) != 1 {
		d.miss("the IAM Service Reference does not name one action that allows " + operation.Name + ", but " + strconv.Itoa(len(actions)) + ": " + strings.Join(actions, ", "))
		return
	}
	g.allow(operation, actions[0])
}

// call describes a call of an operation but for its inputs.
func (g *generator) call(operation *smithy.Operation) plan.Call {
	action := g.actionOf[operation]
	secret := secretPaths(operation.Output, "", nil)
	if slices.Contains(secret, "") {
		g.fail(fmt.Errorf("%w: the API model marks the whole answer of %s sensitive, and a path cannot say that", ErrMiss, operation.Name))
	}
	notSaved, _ := hints.Lookup[[]string](g.hints, hints.NotSaved, action)
	for _, path := range notSaved {
		if !hasPath(operation.Output, path) {
			g.fail(fmt.Errorf("%w: the hint %s for %s names %s, which the answer does not have", ErrHint, hints.NotSaved, action, path))
		}
	}
	return plan.Call{
		Service: operation.Service, Operation: operation.Name, Action: action,
		Secret: secret, NotSaved: notSaved, Documents: documentPaths(operation.Output, "", nil),
	}
}

// otherName returns the hinted other name of a member: the type's own hint, or else the
// service's.
func (g *generator) otherName(d *draft, member string) (string, bool) {
	if name, has := hints.Lookup[string](g.hints, hints.FieldFor, d.Type+":"+member); has {
		return name, true
	}
	return hints.Lookup[string](g.hints, hints.FieldFor, d.prefix+":"+member)
}

// operations returns the names of the operations that a plan calls.
func (d *draft) operations() []string {
	if !d.started() {
		return nil
	}
	names := []string{d.List.Operation}
	for _, read := range d.Reads {
		names = append(names, read.Operation)
	}
	return names
}

// sortedKeys returns the keys of a map in order.
func sortedKeys[V any](from map[string]V) []string {
	return slices.Sorted(maps.Keys(from))
}

// asText returns a value as JSON whose members are in order, so that two values are equal
// where their texts are.
func asText(value any) string {
	text, err := json.Marshal(value, json.Deterministic(true), jsontext.WithIndent(""))
	if err != nil {
		panic(fmt.Sprintf("a plan as JSON: %v", err))
	}
	return string(text)
}

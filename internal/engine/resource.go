package engine

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/plan"
)

// accountId is the form of an AWS account's ID.
var accountId = regexp.MustCompile(`^[0-9]{12}$`)

// resource reads a listed item and returns its record.
func (r *runner) resource(ctx context.Context, at place, item Object) (plugin.Resource, error) {
	id, parentId, err := r.idOf(at, item)
	if err != nil {
		return plugin.Resource{}, err
	}
	one := &reading{runner: r, place: at, id: id, parentId: parentId, item: item, read: Object{}}
	for i := range r.plan.Reads {
		if err = one.ask(ctx, &r.plan.Reads[i]); err != nil {
			return plugin.Resource{}, err
		}
	}
	record, err := one.record()
	if err == nil {
		r.keep(Listed{Id: id, Item: item, Inputs: at.inputs, Read: one.read})
	}
	return record, err
}

// record builds the record of a resource whose reads are made.
func (r *reading) record() (plugin.Resource, error) {
	for _, operation := range r.absent {
		r.note(operation, "NotFound")
	}
	properties := maps.Clone(r.item)
	for operation, answer := range r.read {
		if _, has := properties[operation]; has {
			return plugin.Resource{}, fmt.Errorf("%w: the listed item has a member with the name of the read %s", ErrPlan, operation)
		}
		properties[operation] = answer
	}
	record := plugin.Resource{
		ResourceId: r.id, ResourceType: r.plan.Type, SubAccountId: r.env.Unit.SubAccountId, RegionId: r.env.Unit.RegionId,
		ParentResourceId: r.parentId, AvailabilityZone: zoneOf(r.item, r.plan.Zones),
		Unread: r.unread,
	}
	var err error
	if record.Tags, err = tagsAt(properties, r.plan.Tags); err != nil {
		return plugin.Resource{}, err
	}
	for _, fill := range []struct {
		path string
		to   *string
	}{{r.plan.Name.Path, &record.ResourceName}, {r.plan.UniqueId, &record.UniqueId}, {r.plan.CreatedTime, &record.CreatedTime}} {
		if *fill.to, err = textAt(properties, fill.path); err != nil {
			return plugin.Resource{}, err
		}
	}
	record.Relationships = references(properties, r.plan.InRecord(r.plan.References), append([]string{r.id, record.UniqueId}, r.plan.Placeholders...))
	if r.plan.Name.Tag != "" {
		record.ResourceName = record.Tags[r.plan.Name.Tag]
	}
	if err = r.own(&record); err != nil {
		return plugin.Resource{}, err
	}
	if record.Properties, err = json.Marshal(properties, json.Deterministic(true)); err != nil {
		return plugin.Resource{}, fmt.Errorf("encode the properties: %w", err)
	}
	return record, nil
}

// own fills what a record says of its owner. An item of another owner is kept only if a
// resource refers to it, unless the list call asked for some items alone.
func (r *reading) own(record *plugin.Resource) error {
	owner, err := textAt(r.item, r.plan.Owner)
	if r.plan.OwnerInArn {
		owner = accountOf(r.id)
	}
	if err != nil || owner == "" || owner == r.env.Unit.SubAccountId {
		return err
	}
	record.ManagedBy, record.KeepIfReferenced = "ServiceProvider", !r.plan.List.Narrowed()
	if !accountId.MatchString(owner) {
		return nil
	}
	record.OwnerAccountId = owner
	isProvider := false
	if r.env.OwnerOf != nil {
		record.OwnerAccountName, isProvider = r.env.OwnerOf(owner)
	}
	if !isProvider {
		record.ManagedBy = "OtherAccount"
	}
	return nil
}

// accountOf returns the account part of an ARN.
func accountOf(arn string) string {
	parts := strings.SplitN(arn, ":", arnParts)
	if len(parts) < arnParts {
		return ""
	}
	return parts[4]
}

// Check returns [ErrPlan] for a plan that says something the engine does not carry out.
func Check(p *plan.Plan) error {
	var cannot []string
	add := func(is bool, what string) {
		if is {
			cannot = append(cannot, what)
		}
	}
	add(!slices.Contains([]plan.Rule{plan.Member, plan.Format, plan.Derived}, p.ResourceId.Rule), "a ResourceId with no rule")
	for name, binding := range p.List.Inputs {
		add(!slices.Contains([]plan.Source{plan.FromValue, plan.FromEachSet, plan.FromParent, plan.FromParents, plan.FromScanUnit, plan.FromCall}, binding.From), "a value from "+string(binding.From)+" for "+name+" of the list call")
	}
	for _, read := range p.Reads {
		for name, binding := range read.Inputs {
			known := slices.Contains([]plan.Source{plan.FromResourceId, plan.FromParent, plan.FromScanUnit, plan.FromRead, plan.FromEachValue}, binding.From) || binding.From == plan.FromItem && binding.Path != "" ||
				binding.From == plan.FromCall && inputLike(p, binding) != ""
			add(!known, "a value from "+string(binding.From)+" for "+name+" of "+read.Operation)
		}
	}
	if len(cannot) > 0 {
		return fmt.Errorf("%w: the plan of %s has %s", ErrPlan, p.Type, strings.Join(cannot, ", "))
	}
	return nil
}

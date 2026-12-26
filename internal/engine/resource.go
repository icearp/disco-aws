package engine

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"strings"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/plan"
)

// accountId is the form of an AWS account's ID.
var accountId = regexp.MustCompile(`^[0-9]{12}$`)

// resource reads a listed item and returns its record.
func (r runner) resource(ctx context.Context, item Object) (plugin.Resource, error) {
	id, err := r.idOf(item)
	if err != nil {
		return plugin.Resource{}, err
	}
	one := &reading{runner: r, id: id, item: item, read: Object{}}
	for i := range r.plan.Reads {
		if err := one.ask(ctx, &r.plan.Reads[i]); err != nil {
			return plugin.Resource{}, err
		}
	}
	return one.record()
}

// idOf returns the ResourceId of a listed item, by the plan's rule.
func (r runner) idOf(item Object) (string, error) {
	rule := r.plan.ResourceId
	if rule.Rule == plan.Format {
		return r.arnOf(item)
	}
	id, err := textAt(item, rule.Path)
	if err == nil && id == "" {
		err = fmt.Errorf("%w: a listed item has no %s, which is its ResourceId", ErrPlan, rule.Path)
	}
	return id, err
}

// arnOf returns the ARN of a listed item that does not have it, from the plan's ARN format.
func (r runner) arnOf(item Object) (string, error) {
	values := map[string]string{"Partition": r.env.Unit.PartitionId, "Region": r.env.Unit.RegionId, "Account": r.env.Unit.SubAccountId}
	var err error
	for part, path := range r.plan.ResourceId.Parts {
		text, problem := textAt(item, path)
		values[part], err = text, errors.Join(err, problem)
	}
	arn := os.Expand(r.plan.ResourceId.Format, func(part string) string {
		if values[part] == "" {
			err = errors.Join(err, fmt.Errorf("%w: nothing gives a listed item the part %s of its ARN", ErrPlan, part))
		}
		return values[part]
	})
	return arn, err
}

// record builds the record of a resource whose reads are made.
func (r *reading) record() (plugin.Resource, error) {
	properties := maps.Clone(r.item)
	for operation, answer := range r.read {
		if _, has := properties[operation]; has {
			return plugin.Resource{}, fmt.Errorf("%w: the listed item has a member with the name of the read %s", ErrPlan, operation)
		}
		properties[operation] = answer
	}
	record := plugin.Resource{
		ResourceId: r.id, ResourceType: r.plan.Type, SubAccountId: r.env.Unit.SubAccountId, RegionId: r.env.Unit.RegionId,
		Relationships: references(properties, r.id), Unread: r.unread,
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
	if r.plan.Name.Tag != "" {
		record.ResourceName = record.Tags[r.plan.Name.Tag]
	}
	r.own(&record)
	if record.Properties, err = json.Marshal(properties, json.Deterministic(true)); err != nil {
		return plugin.Resource{}, fmt.Errorf("encode the properties: %w", err)
	}
	return record, nil
}

// own fills what a record says of its owner. An item of another owner is kept only if a
// resource refers to it, unless the list call asked for some items alone.
func (r *reading) own(record *plugin.Resource) {
	if !r.plan.OwnerInArn {
		return
	}
	switch owner := accountOf(r.id); {
	case owner == "" || owner == r.env.Unit.SubAccountId:
		return
	case accountId.MatchString(owner):
		record.ManagedBy, record.OwnerAccountId = "OtherAccount", owner
	default:
		record.ManagedBy = "ServiceProvider"
	}
	record.KeepIfReferenced = len(r.plan.List.Inputs) == 0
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
	add(p.ResourceId.Rule != plan.Member && p.ResourceId.Rule != plan.Format, "a ResourceId under a parent")
	add(len(p.List.Items) == 0, "an answer that is one item")
	add(len(p.List.MoreItems) > 0, "several lists of items")
	add(len(p.List.ParentWhere) > 0, "items that are the parent")
	add(p.List.ById != nil, "items that are read by ID")
	add(p.Owner != "", "a member that names the owner")
	add(len(p.Zones) > 0, "an availability zone")
	add(p.CallRegion != "", "a Region of its own for the calls")
	for name, binding := range p.List.Inputs {
		add(binding.From != plan.FromEachSet, "a value from "+string(binding.From)+" for "+name+" of the list call")
	}
	for _, read := range p.Reads {
		add(len(read.NotSaved) > 0, "a value of "+read.Operation+" that is not saved")
		for name, binding := range read.Inputs {
			known := binding.From == plan.FromResourceId || binding.From == plan.FromItem && binding.Path != "" || binding.From == plan.FromRead && binding.Path == ""
			add(!known, "a value from "+string(binding.From)+" for "+name+" of "+read.Operation)
		}
	}
	if len(cannot) > 0 {
		return fmt.Errorf("%w: the plan of %s has %s", ErrPlan, p.Type, strings.Join(cannot, ", "))
	}
	return nil
}

package engine

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/plan"
)

// idOf returns the ResourceId of a listed item, by the plan's rule, and that of its parent, which
// is empty for a resource that is listed under none.
func (r *runner) idOf(at place, item Object) (id, parentId string, err error) {
	if at.parent != nil {
		parentId = at.parent.Id
	}
	rule := r.plan.ResourceId
	switch rule.Rule {
	case plan.Derived:
		return r.derivedId(at, item)
	case plan.Format:
		id, err = r.arnOf(item)
	case plan.Member:
		id, err = textAt(item, rule.Path)
		if err == nil && id == "" {
			err = fmt.Errorf("%w: a listed item has no %s, which is its ResourceId", ErrPlan, rule.Path)
		}
	}
	return id, parentId, err
}

// arnOf returns the ARN of a listed item that does not have it, from the plan's ARN format. An
// item of another account has that account in its ARN, and one of AWS has aws.
func (r *runner) arnOf(item Object) (string, error) {
	values := map[string]string{"Partition": r.env.Unit.PartitionId, "Region": r.env.Unit.RegionId, "Account": r.env.Unit.SubAccountId}
	owner, err := textAt(item, r.plan.Owner)
	if owner != "" {
		values["Account"] = strings.ToLower(owner)
	}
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

// keyOf returns the fields that tell an item from the others under its parent. AWS leaves out a
// field that does not apply, and it is then empty, but not every field can be.
func keyOf(rule plan.ResourceId, item Object) ([]plugin.KeyField, error) {
	fields := make([]plugin.KeyField, 0, len(rule.Key))
	found := false
	for _, path := range rule.Key {
		value, has := valueAt(item, path)
		text, err := keyText(value)
		if has && err != nil || !has && !slices.Contains(rule.MayBeAbsent, path) {
			return nil, fmt.Errorf("%w: a listed item has no %s that can be in its ID", ErrPlan, path)
		}
		found = found || has
		fields = append(fields, plugin.KeyField{Name: path[strings.LastIndex(path, ".")+1:], Value: text})
	}
	if len(fields) > 0 && !found {
		return nil, fmt.Errorf("%w: a listed item has none of %s, which are its ID", ErrPlan, strings.Join(rule.Key, ", "))
	}
	return fields, nil
}

// keyText returns a value as it stands in an ID.
func keyText(value Value) (string, error) {
	switch given := value.(type) {
	case string:
		return given, nil
	case int64:
		return strconv.FormatInt(given, 10), nil
	case bool:
		return strconv.FormatBool(given), nil
	default:
		return "", fmt.Errorf("%w: a value of the kind %T is in an ID", ErrPlan, value)
	}
}

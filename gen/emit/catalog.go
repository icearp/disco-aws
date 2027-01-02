package emit

import (
	"crypto/sha256"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/gen/smithy"
	"github.com/icearp/disco-aws/internal/plan"
)

// Catalog returns what disco-aws collects: one entry for each plan, in the order of their
// names. It gives [ErrCannotEmit] for two plans of one name, and for a plan that runs after a
// type that has none.
func Catalog(models []*smithy.Model, plans []plan.Plan) ([]plugin.Collector, error) {
	names := map[string]string{}
	for _, one := range plans {
		names[one.Type] = collectorId(one)
	}
	catalog := make([]plugin.Collector, 0, len(plans))
	var errs []error
	for _, one := range plans {
		entry, err := collectorOf(models, one, names)
		catalog, errs = append(catalog, entry), append(errs, err)
	}
	slices.SortFunc(catalog, func(a, b plugin.Collector) int { return strings.Compare(a.CollectorId, b.CollectorId) })
	for i := 1; i < len(catalog); i++ {
		if one, other := catalog[i-1], catalog[i]; one.CollectorId == other.CollectorId {
			errs = append(errs, fmt.Errorf("%w for the catalog: %s and %s are both %s", ErrCannotEmit, one.ResourceTypes, other.ResourceTypes, one.CollectorId))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return catalog, nil
}

// collectorId returns the name of the collector of a plan, as aws.ec2.flowlog: the API service
// and the type's own name.
func collectorId(one plan.Plan) string {
	return "aws." + one.List.Service + "." + strings.ToLower(one.Type[strings.LastIndex(one.Type, ":")+1:])
}

// collectorOf returns the catalog's entry for a plan. names holds the collector of each type.
func collectorOf(models []*smithy.Model, one plan.Plan, names map[string]string) (plugin.Collector, error) {
	made := plugin.Collector{
		CollectorId: collectorId(one), ApiService: one.List.Service, ResourceTypes: []string{one.Type},
		Replacement: map[string]string{one.Type: replacementOf(one)}, Level: plugin.PerRegion,
	}
	if one.Global {
		made.Level = plugin.PerSubAccount
	}
	permissions := slices.Clone(one.MoreActions)
	for _, call := range one.Calls() {
		permissions = append(permissions, call.Action)
	}
	made.Permissions = inOrder(permissions)

	namedBy := []string{}
	if one.List.ById != nil {
		namedBy = one.List.ById.NamedBy
	}
	var errs []error
	for _, name := range slices.Concat(parentsOf(one), namedBy) {
		if names[name] == "" {
			errs = append(errs, fmt.Errorf("%w for the catalog: %s runs after %s, which has no plan", ErrCannotEmit, one.Type, name))
		}
	}
	collectorsOf := func(types []string) []string {
		ids := make([]string, 0, len(types))
		for _, name := range types {
			ids = append(ids, names[name])
		}
		return inOrder(ids)
	}
	made.Parents = collectorsOf(parentsOf(one))
	made.RunsAfter = collectorsOf(slices.Concat(parentsOf(one), namedBy))

	operations := map[[2]string]*smithy.Operation{}
	for _, model := range models {
		if model.Service == one.List.Service {
			made.ServiceName = model.Title
		}
		for _, operation := range model.Operations {
			operations[[2]string{model.Service, operation.Name}] = operation
		}
	}
	addPaths(&made, one, operations)
	made.SchemaHash = schemaHash(made)
	return made, errors.Join(errs...)
}

// replacementOf returns what shows that a resource was replaced.
func replacementOf(one plan.Plan) string {
	switch {
	case one.UniqueId != "":
		return "UniqueId"
	case one.CreatedTime != "":
		return "CreatedTime"
	default:
		return "None"
	}
}

// parentsOf returns the types that the resources of a plan are listed under.
func parentsOf(one plan.Plan) []string {
	parents := slices.Clone(one.ResourceId.Parents)
	for _, name := range slices.Sorted(maps.Keys(one.List.Inputs)) {
		binding := one.List.Inputs[name]
		if binding.From == plan.FromParent {
			parents = append(parents, binding.Type)
		}
		for _, parent := range binding.Parents {
			parents = append(parents, parent.Type)
		}
	}
	return parents
}

// inOrder returns texts in order, each once, and nil for none.
func inOrder(texts []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(texts)))
}

// schemaHash returns the fingerprint of the entry's lists of paths.
func schemaHash(entry plugin.Collector) string {
	text, err := json.Marshal([][]string{entry.Fields, entry.Volatile, entry.SecretPaths, entry.Ordered, entry.References})
	if err != nil {
		panic(fmt.Sprintf("lists of text cannot be written as JSON: %v", err))
	}
	return fmt.Sprintf("%x", sha256.Sum256(text))
}

// catalogText returns the text of the function that returns the catalog.
func catalogText(catalog []plugin.Collector) string {
	var text strings.Builder
	text.WriteString("// Catalog returns what disco-aws collects, in the order of the names.\nfunc Catalog() []plugin.Collector {\nreturn []plugin.Collector{\n")
	for _, entry := range catalog {
		name := entry.ResourceTypes[0]
		fmt.Fprintf(&text, "{\nCollectorId: %q,\nApiService: %q,\nServiceName: %q,\n", entry.CollectorId, entry.ApiService, entry.ServiceName)
		fmt.Fprintf(&text, "ResourceTypes: []string{%q},\nReplacement: map[string]string{%q: %q},\nLevel: %q,\n", name, name, entry.Replacement[name], entry.Level)
		for _, list := range []struct {
			name   string
			values []string
		}{
			{"Permissions", entry.Permissions},
			{"RunsAfter", entry.RunsAfter},
			{"Parents", entry.Parents},
			{"Fields", entry.Fields},
			{"Volatile", entry.Volatile},
			{"SecretPaths", entry.SecretPaths},
			{"Ordered", entry.Ordered},
			{"References", entry.References},
		} {
			if len(list.values) > 0 {
				fmt.Fprintf(&text, "%s: %s,\n", list.name, listText(list.values))
			}
		}
		fmt.Fprintf(&text, "SchemaHash: %q,\n},\n", entry.SchemaHash)
	}
	text.WriteString("}\n}\n")
	return text.String()
}

// listText returns a list of texts as Go code, with one on each line.
func listText(values []string) string {
	var text strings.Builder
	text.WriteString("[]string{\n")
	for _, value := range values {
		fmt.Fprintf(&text, "%q,\n", value)
	}
	text.WriteString("}")
	return text.String()
}

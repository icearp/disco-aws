package planner

import (
	"path"
	"slices"
	"strings"

	"github.com/icearp/disco-aws/gen/published"
	"github.com/icearp/disco-aws/gen/smithy"
)

// catalog finds operations by the IAM action that allows them.
type catalog struct {
	// byPrefix holds operations by IAM prefix and by their name in lower case. byService
	// holds them by API service.
	byPrefix, byService map[string]map[string]*smithy.Operation

	// actions are the IAM actions by their whole name in lower case.
	actions map[string]published.Action

	// formats are the ARN formats by IAM prefix and by the squashed name of the resource.
	formats map[string]map[string][]string
}

// newCatalog returns the catalog of some API models and the IAM Service References.
func newCatalog(models []*smithy.Model, references []*published.Reference) *catalog {
	c := &catalog{
		byPrefix: map[string]map[string]*smithy.Operation{}, byService: map[string]map[string]*smithy.Operation{},
		actions: map[string]published.Action{}, formats: map[string]map[string][]string{},
	}
	ordered := slices.SortedFunc(slices.Values(models), func(a, b *smithy.Model) int { return strings.Compare(a.Service, b.Service) })
	for _, model := range ordered {
		c.addModel(model)
	}
	for _, reference := range references {
		for _, action := range reference.Actions {
			c.actions[strings.ToLower(action.Name)] = action
		}
		c.formats[reference.Service] = map[string][]string{}
		for resource, formats := range reference.Formats {
			c.formats[reference.Service][squash(resource)] = formats
		}
	}
	return c
}

// addModel adds the operations of one API model. Where models that share an IAM prefix
// share the name of an operation, the model that is named like the prefix has it: s3 before
// s3control.
func (c *catalog) addModel(model *smithy.Model) {
	prefix := model.SigningName
	if c.byPrefix[prefix] == nil {
		c.byPrefix[prefix] = map[string]*smithy.Operation{}
	}
	c.byService[model.Service] = map[string]*smithy.Operation{}
	for _, operation := range model.Operations {
		key := strings.ToLower(operation.Name)
		c.byService[model.Service][key] = operation
		if _, taken := c.byPrefix[prefix][key]; !taken || model.Service == prefix {
			c.byPrefix[prefix][key] = operation
		}
	}
}

// allowedBy returns the operations that an IAM action stands for: the one of its own name and
// its later versions, or else those that the Service Reference says it allows.
func (c *catalog) allowedBy(action string) []*smithy.Operation {
	prefix, name, _ := strings.Cut(strings.ToLower(action), ":")
	named, isNamed := c.byPrefix[prefix][name]
	var found []*smithy.Operation
	if isNamed {
		found = append(found, named)
	}
	for _, operationName := range c.actions[prefix+":"+name].Operations {
		operation, has := c.byPrefix[prefix][strings.ToLower(operationName)]
		if has && !operation.Deprecated && (!isNamed || c.isVersionOf(prefix, operation, named)) {
			found = append(found, operation)
		}
	}
	return found
}

// isVersionOf reports whether an operation is a second version of the one that an action is
// named after: the two need the same inputs, and no action has the name of the second. Measured
// on December 26, 2026: S3 answers GetBucketMetadataTableConfiguration with "Use the
// corresponding V2 GetBucketMetadataConfiguration", and both need the action of the first.
func (c *catalog) isVersionOf(prefix string, operation, named *smithy.Operation) bool {
	_, hasAction := c.actions[strings.ToLower(prefix+":"+operation.Name)]
	return operation != named && !hasAction && slices.Equal(required(operation), required(named))
}

// allowing returns the IAM actions that allow an operation: the one of its own name, or else
// those that the Service Reference says it needs.
func (c *catalog) allowing(prefix, operation string) []string {
	if own, has := c.actions[strings.ToLower(prefix+":"+operation)]; has {
		return []string{own.Name}
	}
	var found []string
	for _, name := range sortedKeys(c.actions) {
		action := c.actions[name]
		ofPrefix := strings.HasPrefix(name, prefix+":")
		if ofPrefix && slices.ContainsFunc(action.Operations, func(allowed string) bool { return strings.EqualFold(allowed, operation) }) {
			found = append(found, action.Name)
		}
	}
	return found
}

// matching returns the operations of an IAM prefix that a pattern of an action's name, such
// as describe*, stands for, in the order of their names.
func (c *catalog) matching(prefix, pattern string) []*smithy.Operation {
	var found []*smithy.Operation
	for name, operation := range c.byPrefix[prefix] {
		if matches, err := path.Match(pattern, name); err == nil && matches {
			found = append(found, operation)
		}
	}
	slices.SortFunc(found, func(a, b *smithy.Operation) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return found
}

// in returns the operation of a name in the model of one API service, or nil.
func (c *catalog) in(service, name string) *smithy.Operation {
	return c.byService[service][strings.ToLower(name)]
}

// resourcesOf returns the squashed names of the resources that an IAM action acts on.
func (c *catalog) resourcesOf(action string) []string {
	var names []string
	for _, resource := range c.actions[strings.ToLower(action)].Resources {
		names = append(names, squash(resource))
	}
	return names
}

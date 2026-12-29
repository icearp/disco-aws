// Package published reads the files that AWS publishes about its services beside their API
// models: the IAM Service Reference, the CloudFormation schemas and the endpoints of the
// SDK for Go.
package published

import (
	"archive/zip"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// Action is one IAM action of a service.
type Action struct {
	// Name is the action's name with its service, as "ec2:DescribeInstances".
	Name string

	// Resources are the names of the resources that the action can be limited to.
	Resources []string

	// Writes says that the action changes something, permissions included. DataPlane says
	// that it reads or writes the data in a resource, and not its settings.
	Writes, DataPlane bool

	// Operations are the API operations that the action allows.
	Operations []string
}

// Reference is the IAM Service Reference of one service.
type Reference struct {
	// Service is the prefix of the service's actions.
	Service string

	// Actions are the service's actions, in the order of the file.
	Actions []Action

	// Formats are the ARN formats of the service's resources, by the resource's name.
	Formats map[string][]string
}

// ErrBadFile is the error of a file that is not what its name says.
var ErrBadFile = errors.New("the published file cannot be read")

// referenceFile is the JSON form of a Reference.
type referenceFile struct {
	Name    string `json:"Name"`
	Actions []struct {
		Name        string `json:"Name"`
		Annotations struct {
			Properties struct {
				IsWrite                bool `json:"IsWrite"`
				IsPermissionManagement bool `json:"IsPermissionManagement"`
				IsDataPlane            bool `json:"IsDataPlane"`
			} `json:"Properties"`
		} `json:"Annotations"`
		Resources []struct {
			Name string `json:"Name"`
		} `json:"Resources"`
	} `json:"Actions"`
	Operations []struct {
		Name              string `json:"Name"`
		AuthorizedActions []struct {
			Name    string `json:"Name"`
			Service string `json:"Service"`
		} `json:"AuthorizedActions"`
	} `json:"Operations"`
	Resources []struct {
		Name       string   `json:"Name"`
		ARNFormats []string `json:"ARNFormats"`
	} `json:"Resources"`
}

// ReadReference reads the text of a service's IAM Service Reference. It gives [ErrBadFile]
// for text that is none.
func ReadReference(text []byte) (*Reference, error) {
	var file referenceFile
	if err := json.Unmarshal(text, &file); err != nil {
		return nil, fmt.Errorf("%w: an IAM Service Reference: %w", ErrBadFile, err)
	}
	if file.Name == "" || len(file.Actions) == 0 {
		return nil, fmt.Errorf("%w: an IAM Service Reference with the name %q and %d actions", ErrBadFile, file.Name, len(file.Actions))
	}
	allows := map[string][]string{}
	for _, operation := range file.Operations {
		for _, action := range operation.AuthorizedActions {
			key := strings.ToLower(action.Service + ":" + action.Name)
			allows[key] = append(allows[key], operation.Name)
		}
	}
	reference := &Reference{Service: file.Name, Formats: map[string][]string{}}
	for _, action := range file.Actions {
		name := file.Name + ":" + action.Name
		properties := action.Annotations.Properties
		read := Action{
			Name: name, Writes: properties.IsWrite || properties.IsPermissionManagement, DataPlane: properties.IsDataPlane,
			Operations: allows[strings.ToLower(name)],
		}
		for _, resource := range action.Resources {
			read.Resources = append(read.Resources, resource.Name)
		}
		reference.Actions = append(reference.Actions, read)
	}
	for _, resource := range file.Resources {
		reference.Formats[resource.Name] = resource.ARNFormats
	}
	return reference, nil
}

// Schema is what the generator reads of the CloudFormation schema of one resource type.
type Schema struct {
	// Type is the type's name, as AWS::EC2::Instance.
	Type string

	// Handlers are the IAM actions that CloudFormation says it needs to list, read or
	// delete a resource, by "list", "read" and "delete".
	Handlers map[string][]string

	// Properties are the names of the type's properties.
	Properties []string

	// Key are the names of the properties that tell two resources of the type apart.
	Key []string

	// Taggable says that a resource of the type can have tags.
	Taggable bool
}

// schemaFile is the JSON form of a Schema.
type schemaFile struct {
	TypeName string `json:"typeName"`
	Handlers map[string]struct {
		Permissions []string `json:"permissions"`
	} `json:"handlers"`
	Properties        map[string]struct{} `json:"properties"`
	PrimaryIdentifier []string            `json:"primaryIdentifier"`
	Tagging           *struct {
		Taggable    *bool  `json:"taggable"`
		TagProperty string `json:"tagProperty"`
	} `json:"tagging"`
}

// Readable reports whether the type has a handler that lists or reads a resource. Without
// one, nothing says how to read the type.
func (s Schema) Readable() bool {
	_, lists := s.Handlers["list"]
	_, reads := s.Handlers["read"]
	return lists || reads
}

// ReadSchemas reads the schemas of the types whose names start with one of the namespaces,
// such as "AWS::EC2::", from AWS's archive of all of them. It returns them in the order of
// their types, and the names of all types of the archive in order.
//
// It gives [ErrBadFile] for an archive that it cannot read.
func ReadSchemas(archive *zip.Reader, namespaces []string) (schemas []Schema, all []string, err error) {
	for _, entry := range archive.File {
		schema, err := readSchema(entry)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: the CloudFormation schema %s: %w", ErrBadFile, entry.Name, err)
		}
		all = append(all, schema.Type)
		if slices.ContainsFunc(namespaces, func(namespace string) bool { return strings.HasPrefix(schema.Type, namespace) }) {
			schemas = append(schemas, schema)
		}
	}
	slices.SortFunc(schemas, func(a, b Schema) int { return strings.Compare(a.Type, b.Type) })
	slices.Sort(all)
	return schemas, all, nil
}

// readSchema reads one file of the archive.
func readSchema(entry *zip.File) (Schema, error) {
	from, err := entry.Open()
	if err != nil {
		return Schema{}, fmt.Errorf("open it: %w", err)
	}
	text, err := io.ReadAll(from)
	if err = errors.Join(err, from.Close()); err != nil {
		return Schema{}, fmt.Errorf("read it: %w", err)
	}
	var file schemaFile
	if err := json.Unmarshal(text, &file); err != nil {
		return Schema{}, fmt.Errorf("its JSON: %w", err)
	}
	if file.TypeName == "" {
		return Schema{}, errors.New("it has no typeName")
	}
	schema := Schema{Type: file.TypeName, Handlers: map[string][]string{}}
	for name, handler := range file.Handlers {
		schema.Handlers[name] = handler.Permissions
	}
	for name := range file.Properties {
		schema.Properties = append(schema.Properties, name)
	}
	slices.Sort(schema.Properties)
	for _, path := range file.PrimaryIdentifier {
		schema.Key = append(schema.Key, path[strings.LastIndex(path, "/")+1:])
	}
	if file.Tagging != nil {
		schema.Taggable = file.Tagging.TagProperty != ""
		if file.Tagging.Taggable != nil {
			schema.Taggable = *file.Tagging.Taggable
		}
	}
	return schema, nil
}

// endpointsFile is the JSON form of the SDK's endpoints.
type endpointsFile struct {
	Partitions []struct {
		Partition string              `json:"partition"`
		Regions   map[string]struct{} `json:"regions"`
		Services  map[string]struct {
			IsRegionalized *bool `json:"isRegionalized"`
		} `json:"services"`
	} `json:"partitions"`
}

// Endpoints is what the SDK knows about the partition aws.
type Endpoints struct {
	// Regions are the names of the Regions, in order.
	Regions []string

	// Global are the names of the services that have one endpoint for the whole partition, in
	// order.
	Global []string
}

// ReadEndpoints reads the text of the SDK's endpoints. It gives [ErrBadFile] for text without
// the partition aws.
func ReadEndpoints(text []byte) (Endpoints, error) {
	var file endpointsFile
	if err := json.Unmarshal(text, &file); err != nil {
		return Endpoints{}, fmt.Errorf("%w: the SDK's endpoints: %w", ErrBadFile, err)
	}
	for _, partition := range file.Partitions {
		if partition.Partition != "aws" {
			continue
		}
		found := Endpoints{Regions: slices.Sorted(maps.Keys(partition.Regions))}
		for name, service := range partition.Services {
			if service.IsRegionalized != nil && !*service.IsRegionalized {
				found.Global = append(found.Global, name)
			}
		}
		slices.Sort(found.Global)
		return found, nil
	}
	return Endpoints{}, fmt.Errorf("%w: the SDK's endpoints have no partition aws", ErrBadFile)
}

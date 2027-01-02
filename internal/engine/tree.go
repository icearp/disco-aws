package engine

import (
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/plan"
)

// arnParts is the number of parts of an ARN. The last one can hold more colons.
const arnParts = 6

// valueAt returns what an object holds at a path of member names. has is false where a member
// on the way is not there.
func valueAt(object Object, path string) (value Value, has bool) {
	value = object
	for name := range strings.SplitSeq(path, ".") {
		inner, isObject := value.(Object)
		if !isObject {
			return nil, false
		}
		if value, has = inner[name]; !has {
			return nil, false
		}
	}
	return value, true
}

// textAt returns the text that an object holds at a path, or empty text where nothing is there.
func textAt(object Object, path string) (string, error) {
	value, has := valueAt(object, path)
	text, isText := value.(string)
	if has && !isText {
		return "", fmt.Errorf("%w: %s is no text", ErrPlan, path)
	}
	return text, nil
}

// listAt returns the list that an object holds at a path, or an empty one where nothing is
// there: AWS leaves some empty lists out.
func listAt(object Object, path string) ([]Value, error) {
	value, has := valueAt(object, path)
	list, isList := value.([]Value)
	if has && !isList {
		return nil, fmt.Errorf("%w: %s is no list", ErrPlan, path)
	}
	return list, nil
}

// membersAt returns what each structure of a list in an object holds at a path, or the elements
// of the list themselves without one.
func membersAt(object Object, list, path string) ([]Value, error) {
	values, err := listAt(object, list)
	if err != nil || path == "" {
		return values, err
	}
	members := make([]Value, 0, len(values))
	for _, one := range values {
		structure, _ := one.(Object) //nolint:errcheck // what is no structure holds nothing at a path
		value, has := valueAt(structure, path)
		if !has {
			return nil, fmt.Errorf("%w: an element of %s has no %s", ErrPlan, list, path)
		}
		members = append(members, value)
	}
	return members, nil
}

// appendObjects appends the elements of a list of structures in an object.
func appendObjects(to []Object, object Object, path string) ([]Object, error) {
	list, err := listAt(object, path)
	if err != nil {
		return nil, err
	}
	for _, element := range list {
		one, isObject := element.(Object)
		if !isObject {
			return nil, fmt.Errorf("%w: %s is no list of structures", ErrPlan, path)
		}
		to = append(to, one)
	}
	return to, nil
}

// tagsAt returns the tags that an object holds at a path. It reads the shapes that the generator
// takes for tags: a map, or a list of structures with a key and a value, which most services
// name Key and Value, and KMS TagKey and TagValue.
func tagsAt(object Object, path string) (map[string]string, error) {
	tags := map[string]string{}
	at, _ := valueAt(object, path)
	if byKey, isMap := at.(Object); isMap {
		for key, value := range byKey {
			text, isText := value.(string)
			if !isText {
				return nil, fmt.Errorf("%w: %s is no map of tags", ErrPlan, path)
			}
			tags[key] = text
		}
		return tags, nil
	}
	pairs, err := appendObjects(nil, object, path)
	for _, pair := range pairs {
		key, hasKey := textWhere(pair, plan.IsTagKey)
		value, hasValue := textWhere(pair, plan.IsTagValue)
		if !hasKey || !hasValue {
			return nil, fmt.Errorf("%w: %s is no list of tags", ErrPlan, path)
		}
		tags[key] = value
	}
	return tags, err
}

// textWhere returns the text of the member of an object whose name is the wanted one.
func textWhere(object Object, wanted func(name string) bool) (text string, has bool) {
	for name, value := range object {
		if wanted(name) {
			text, has = value.(string)
			return text, has
		}
	}
	return "", false
}

// holdsNothing reports whether a value has no text, number or truth value in it, at any depth.
func holdsNothing(value Value) bool {
	switch given := value.(type) {
	case Object:
		for _, member := range given {
			if !holdsNothing(member) {
				return false
			}
		}
		return true
	case []Value:
		return !slices.ContainsFunc(given, func(element Value) bool { return !holdsNothing(element) })
	default:
		return false
	}
}

// zoneOf returns the one availability zone that an object names at some paths, each of a text or
// a list of texts. It is empty where they name none or several.
func zoneOf(object Object, paths []string) string {
	zone := ""
	for _, path := range paths {
		value, _ := valueAt(object, path)
		names, isList := value.([]Value)
		if !isList {
			names = []Value{value}
		}
		for _, name := range names {
			text, isText := name.(string)
			if isText && text != "" && zone != "" && text != zone {
				return ""
			}
			zone = cmp.Or(zone, text)
		}
	}
	return zone
}

// decodeDocuments replaces the text at some paths of an answer by the JSON object that it
// holds. IAM percent-encodes such text. Text that holds no object stays as it is: the metadata
// of a SAML provider is XML.
func decodeDocuments(answer Object, paths []string) error {
	return atEach(answer, paths, func(holder Object, name string) error {
		text, err := textAt(holder, name)
		if document := documentIn(text); document != nil {
			holder[name] = document
		}
		return err
	})
}

// removeAt removes what is at some paths of an answer.
func removeAt(answer Object, paths []string) error {
	return atEach(answer, paths, func(holder Object, name string) error {
		delete(holder, name)
		return nil
	})
}

// atEach calls a function for each member that some paths lead to, with the object that holds it.
func atEach(answer Object, paths []string, do func(holder Object, name string) error) error {
	for _, path := range paths {
		if err := atPath(answer, path, do); err != nil {
			return fmt.Errorf("the member at %s: %w", path, err)
		}
	}
	return nil
}

// atPath is atEach for one path. "[*]" after a name is every element of a list.
func atPath(object Object, path string, do func(holder Object, name string) error) error {
	first, rest, more := strings.Cut(path, ".")
	name, isList := strings.CutSuffix(first, "[*]")
	value, has := object[name]
	if !has {
		return nil
	}
	if !more {
		return do(object, name)
	}
	inner, isObject := value.(Object)
	if isObject {
		return atPath(inner, rest, do)
	}
	if !isList {
		return fmt.Errorf("%w: %s is no structure", ErrPlan, name)
	}
	elements, err := appendObjects(nil, object, name)
	for _, element := range elements {
		err = errors.Join(err, atPath(element, rest, do))
	}
	return err
}

// documentIn returns the JSON object that text holds, as it is or percent-encoded, or nil where
// it holds none.
func documentIn(text string) Object {
	if document := objectIn(text); document != nil {
		return document
	}
	plain, err := url.PathUnescape(text)
	if err != nil {
		return nil
	}
	return objectIn(plain)
}

// objectIn returns the JSON object that text holds, or nil where it holds none. A number in it
// is a [jsontext.Value], so that it keeps its digits.
func objectIn(text string) Object {
	asWritten := json.UnmarshalFromFunc(func(from *jsontext.Decoder, to *Value) error {
		if from.PeekKind() != '0' {
			return errors.ErrUnsupported
		}
		number, err := from.ReadValue()
		*to = number.Clone()
		return err //nolint:wrapcheck // the decoder that called this adds its own words
	})
	var object Object
	if err := json.Unmarshal([]byte(text), &object, json.WithUnmarshalers(asWritten)); err != nil {
		return nil
	}
	return object
}

// references returns an edge for each text in the properties that is the ARN of another
// resource, or that is at one of the paths, where the unique ID of another resource is. others
// are texts that lead to no other resource: the IDs of the resource itself, and the words that
// stand in place of an ID. A path that leads to one resource twice has one edge.
func references(properties Object, paths, others []string) []plugin.Relationship {
	var edges []plugin.Relationship
	seen := map[plugin.Relationship]bool{}
	eachText(properties, "", func(path, text string) {
		targets := []string{text}
		if !isArn(text) {
			targets = nil
			if slices.Contains(paths, path) {
				targets = targetsIn(text)
			}
		}
		for _, target := range targets {
			edge := plugin.Relationship{RelationshipType: "References", PropertyPath: path, TargetResourceId: target}
			if !slices.Contains(others, target) && !seen[edge] {
				seen[edge] = true
				edges = append(edges, edge)
			}
		}
	})
	return edges
}

// targetsIn returns the unique IDs in a text. A Spot Fleet gives several subnets with a comma
// between them. A text with a slash is the name of an alias, where a KMS key is given by one.
func targetsIn(text string) []string {
	var ids []string
	for part := range strings.SplitSeq(text, ",") {
		if part = strings.TrimSpace(part); part != "" && !strings.Contains(part, "/") {
			ids = append(ids, part)
		}
	}
	return ids
}

// isArn reports whether text is the ARN of one resource. A policy can hold a pattern that is
// like an ARN, with a wildcard or a variable in it, and that names no one resource.
func isArn(text string) bool {
	parts := strings.SplitN(text, ":", arnParts)
	return len(parts) == arnParts && parts[0] == "arn" && parts[1] != "" && parts[2] != "" && parts[5] != "" && !strings.ContainsAny(text, "*?$ \n")
}

// eachText calls a function for each text below a value, with its path in the grammar of the
// core. The order is that of the names.
func eachText(node Value, path string, found func(path, text string)) {
	switch value := node.(type) {
	case string:
		found(path, value)
	case []Value:
		for _, element := range value {
			eachText(element, path+"[*]", found)
		}
	case Object:
		for _, name := range slices.Sorted(maps.Keys(value)) {
			step := memberStep(name)
			if path != "" {
				step = path + "." + step
			}
			eachText(value[name], step, found)
		}
	}
}

// memberStep returns a member's name as a step of a path: in double quotes, as JSON, where it
// starts with a digit or holds anything but letters, digits and underscores.
func memberStep(name string) string {
	bare := name != "" && (name[0] < '0' || name[0] > '9')
	for _, char := range name {
		bare = bare && (char == '_' || char >= '0' && char <= '9' || char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z')
	}
	if bare {
		return name
	}
	quoted, _ := jsontext.AppendQuote(nil, name) //nolint:errcheck // it fails for a name that is no UTF-8, and the encoding of the properties refuses that
	return string(quoted)
}

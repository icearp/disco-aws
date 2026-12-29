package published_test

import (
	"archive/zip"
	"bytes"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/icearp/disco-aws/gen/published"
)

// TestReadReference covers the IAM Service Reference as an input of the generator in part 2
// of "Provider plugin code structure" in the design.
func TestReadReference(t *testing.T) {
	t.Parallel()

	reference, err := published.ReadReference([]byte(`{"Name": "zoo", "Actions": [
		{"Name": "ListAllMyCages", "Annotations": {"Properties": {"IsList": true}}, "Resources": [{"Name": "cage"}]},
		{"Name": "OpenCage", "Annotations": {"Properties": {"IsWrite": true}}},
		{"Name": "GiveKey", "Annotations": {"Properties": {"IsPermissionManagement": true}}},
		{"Name": "GetFilm", "Annotations": {"Properties": {"IsDataPlane": true}}}
	], "Operations": [{"Name": "ListCages", "AuthorizedActions": [{"Name": "ListAllMyCages", "Service": "zoo"}, {"Name": "GetFilm", "Service": "cinema"}]}],
	"Resources": [{"Name": "cage", "ARNFormats": ["arn:${Partition}:zoo:${Region}:${Account}:cage/${CageId}"]}]}`))
	if err != nil {
		t.Fatalf("ReadReference gave the error %v", err)
	}
	want := &published.Reference{
		Service: "zoo",
		Actions: []published.Action{
			{Name: "zoo:ListAllMyCages", Resources: []string{"cage"}, Operations: []string{"ListCages"}},
			{Name: "zoo:OpenCage", Writes: true},
			{Name: "zoo:GiveKey", Writes: true},
			{Name: "zoo:GetFilm", DataPlane: true},
		},
		Formats: map[string][]string{"cage": {"arn:${Partition}:zoo:${Region}:${Account}:cage/${CageId}"}},
	}
	if !reflect.DeepEqual(reference, want) {
		t.Errorf("ReadReference gave %+v, want %+v", reference, want)
	}
	for _, text := range []string{``, `{"Name": "zoo", "Actions": []}`, `{"Actions": [{"Name": "ListCages"}]}`} {
		if reference, err := published.ReadReference([]byte(text)); !errors.Is(err, published.ErrBadFile) || reference != nil {
			t.Errorf("ReadReference of %q gave %+v and the error %v, want nothing and published.ErrBadFile", text, reference, err)
		}
	}
}

// archive returns a zip archive of some files.
func archive(t *testing.T, files map[string]string) *zip.Reader {
	t.Helper()

	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, text := range files {
		file, err := writer.Create(name)
		if err != nil {
			t.Fatalf("make the archive: %v", err)
		}
		if _, err = file.Write([]byte(text)); err != nil {
			t.Fatalf("make the archive: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("make the archive: %v", err)
	}
	reader, err := zip.NewReader(bytes.NewReader(buffer.Bytes()), int64(buffer.Len()))
	if err != nil {
		t.Fatalf("open the archive: %v", err)
	}
	return reader
}

// TestReadSchemas covers the CloudFormation schemas as an input in the same part of the
// design: the types of the planned services, with their key, whether they can have tags,
// and whether a handler can read them.
func TestReadSchemas(t *testing.T) {
	t.Parallel()

	const read = `"handlers": {"read": {"permissions": ["zoo:GetCage"]}}, `
	schemas, all, err := published.ReadSchemas(archive(t, map[string]string{
		"cage.json": `{"typeName": "AWS::Zoo::Cage", ` + read + `"properties": {"Id": {}, "Tags": {}}, "primaryIdentifier": ["/properties/Id"], "tagging": {"taggable": true}}`,
		"bar.json":  `{"typeName": "AWS::Zoo::Bar", ` + read + `"properties": {"Id": {}}, "tagging": {"taggable": false}}`,
		"sign.json": `{"typeName": "AWS::Zoo::Sign", "handlers": {"create": {"permissions": ["zoo:MakeSign"]}}, "properties": {}}`,
		"farm.json": `{"typeName": "AWS::Farm::Barn", ` + read + `"properties": {}}`,
	}), []string{"AWS::Zoo::"})
	if err != nil {
		t.Fatalf("ReadSchemas gave the error %v", err)
	}
	var names []string
	for _, schema := range schemas {
		names = append(names, schema.Type)
	}
	if !slices.Equal(names, []string{"AWS::Zoo::Bar", "AWS::Zoo::Cage", "AWS::Zoo::Sign"}) {
		t.Fatalf("ReadSchemas gave %q, want the bar, the cage and the sign", names)
	}
	if want := []string{"AWS::Farm::Barn", "AWS::Zoo::Bar", "AWS::Zoo::Cage", "AWS::Zoo::Sign"}; !slices.Equal(all, want) {
		t.Errorf("ReadSchemas named the types %q, want %q", all, want)
	}
	cage := schemas[1]
	if !cage.Taggable || !slices.Equal(cage.Key, []string{"Id"}) || !slices.Equal(cage.Handlers["read"], []string{"zoo:GetCage"}) || schemas[0].Taggable {
		t.Errorf("ReadSchemas gave %+v, want the cage with tags, its key and its handler, and the bar without tags", schemas)
	}
	if !cage.Readable() || schemas[2].Readable() {
		t.Errorf("the cage is readable: %t, and the sign: %t, want only the cage", cage.Readable(), schemas[2].Readable())
	}
	if schemas, _, err := published.ReadSchemas(archive(t, map[string]string{"a.json": "{"}), nil); !errors.Is(err, published.ErrBadFile) || schemas != nil {
		t.Errorf("ReadSchemas of a bad file gave %+v and the error %v, want nothing and published.ErrBadFile", schemas, err)
	}
}

// TestReadEndpoints covers "The endpoint file is one more input" of the design.
func TestReadEndpoints(t *testing.T) {
	t.Parallel()

	endpoints, err := published.ReadEndpoints([]byte(`{"partitions": [
		{"partition": "aws-cn", "regions": {"cn-north-1": {}}, "services": {"zoo": {"isRegionalized": false}}},
		{"partition": "aws", "regions": {"us-west-2": {"description": "West"}, "us-east-1": {}}, "services": {"iam": {"isRegionalized": false}, "ec2": {}, "s3": {"isRegionalized": true}}}]}`))
	if err != nil || !slices.Equal(endpoints.Global, []string{"iam"}) || !slices.Equal(endpoints.Regions, []string{"us-east-1", "us-west-2"}) {
		t.Errorf("ReadEndpoints gave %+v and the error %v, want iam, and the Regions us-east-1 and us-west-2", endpoints, err)
	}
	for _, text := range []string{``, `{"partitions": [{"partition": "aws-cn"}]}`} {
		if _, err := published.ReadEndpoints([]byte(text)); !errors.Is(err, published.ErrBadFile) {
			t.Errorf("ReadEndpoints of %q gave the error %v, want published.ErrBadFile", text, err)
		}
	}
}

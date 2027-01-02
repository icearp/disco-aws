package engine_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/engine"
	"github.com/icearp/disco-aws/internal/plan"
)

// one scans a plan whose list call returns one item, and whose read GetCage one answer.
func one(t *testing.T, p *plan.Plan, item, answered engine.Object) (plugin.Resource, error) {
	t.Helper()

	found, _, err := scan(t, p, &service{pages: map[string][]page{"ListCages": answer(listed(item)), "GetCage Name=leo": answer(answered)}})
	if err != nil {
		return plugin.Resource{}, err
	}
	return found[0], nil
}

// TestColumns covers "The paths of the tags, the unique ID, the creation time and the owner" in
// the table of "Provider plugin code structure" in the design, and "ResourceName" in part 3.
// Measured on December 26, 2026: KMS sends the empty value of a tag as empty text.
func TestColumns(t *testing.T) {
	t.Parallel()

	item := leo()
	maps.Copy(item, engine.Object{"CageId": "C1", "Tags": []engine.Value{engine.Object{"Key": "Name", "Value": "Leo's"}, engine.Object{"Key": "wing", "Value": ""}}})
	p := cages(read("GetCage", nil))
	p.Name.Path, p.UniqueId, p.CreatedTime, p.Tags = "Name", "CageId", "GetCage.Cage.Built", "Tags"
	got, err := one(t, p, item, engine.Object{"Cage": engine.Object{"Built": "2026-12-03T00:00:00Z"}})
	want := plugin.Resource{
		ResourceId: leoArn, ResourceName: "leo", ResourceType: "AWS::Zoo::Cage", SubAccountId: account, RegionId: "us-east-1",
		UniqueId: "C1", CreatedTime: "2026-12-03T00:00:00Z", Tags: map[string]string{"Name": "Leo's", "wing": ""}, Properties: got.Properties,
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Run gave %+v and the error %v, want %+v", got, err, want)
	}

	p.Name = plan.Name{Tag: "Name"}
	if got, err = one(t, p, item, engine.Object{}); err != nil || got.ResourceName != "Leo's" || got.CreatedTime != "" {
		t.Errorf("Run gave the name %q, the time %q and the error %v, want that of the tag and none", got.ResourceName, got.CreatedTime, err)
	}
	if got, err = one(t, p, leo(), engine.Object{}); err != nil || got.ResourceName != "" || len(got.Tags) != 0 {
		t.Errorf("Run gave the name %q, the tags %v and the error %v, want none", got.ResourceName, got.Tags, err)
	}
	for name, wrong := range map[string]engine.Object{
		"tags that are text":      {"Tags": "wing"},
		"tags without a key":      {"Tags": []engine.Value{engine.Object{"Value": "a"}}},
		"tags without a value":    {"Tags": []engine.Value{engine.Object{"Key": "a"}}},
		"an ID that is a number":  {"CageId": int64(1)},
		"a member named GetCage":  {"GetCage": "x"},
		"text that is no Unicode": {"Note": "\xff"},
	} {
		bad := leo()
		maps.Copy(bad, wrong)
		if _, err := one(t, p, bad, engine.Object{}); err == nil {
			t.Errorf("an item with %s gave no error", name)
		}
	}
}

// TestTags covers the shapes that the generator takes for tags: a list of structures whose
// members end in key and in value, and a map. It is the row "Tags" of the generation table of the
// design. Measured on December 26, 2026: KMS gives TagKey and TagValue.
func TestTags(t *testing.T) {
	t.Parallel()

	for name, one := range map[string]struct {
		tags  engine.Value
		wrong bool
	}{
		"Key and Value":       {tags: []engine.Value{engine.Object{"Key": "wing", "Value": "east"}}},
		"TagKey and TagValue": {tags: []engine.Value{engine.Object{"TagKey": "wing", "TagValue": "east"}}},
		"a map":               {tags: engine.Object{"wing": "east"}},
		"a map of numbers":    {tags: engine.Object{"wing": int64(1)}, wrong: true},
		"no value":            {tags: []engine.Value{engine.Object{"TagKey": "wing"}}, wrong: true},
	} {
		item := leo()
		item["Tags"] = one.tags
		p := cages()
		p.Tags = "Tags"
		found, _, err := scan(t, p, &service{pages: map[string][]page{"ListCages": answer(listed(item))}})
		if one.wrong {
			if !errors.Is(err, engine.ErrPlan) {
				t.Errorf("tags as %s gave the error %v, want engine.ErrPlan", name, err)
			}
			continue
		}
		if err != nil || len(found) != 1 || !maps.Equal(found[0].Tags, map[string]string{"wing": "east"}) {
			t.Errorf("tags as %s gave %+v and the error %v, want the tag wing", name, found, err)
		}
	}
}

// TestOwner covers "ManagedBy" among the decisions of the design, for a type whose ARN names the
// owner.
func TestOwner(t *testing.T) {
	t.Parallel()

	const vendor, ofAWS, other = "111122223333", "444455556666", "000000000000"
	narrow := map[string]plan.Binding{"Scope": {From: plan.FromEachSet, Values: []jsontext.Value{jsontext.Value(`"mine"`)}}}
	for name, test := range map[string]struct {
		owner     string
		inputs    map[string]plan.Binding
		managedBy string
		ownerId   string
		ownerName string
		isKept    bool // whether it stays also where nothing refers to it
	}{
		"its own account":            {owner: account, isKept: true},
		"none":                       {isKept: true},
		"the provider":               {owner: "aws", managedBy: "ServiceProvider"},
		"the provider, by a filter":  {owner: "aws", inputs: narrow, managedBy: "ServiceProvider", isKept: true},
		"the provider, by one value": {owner: "aws", inputs: map[string]plan.Binding{"Of": {From: plan.FromValue, Values: []jsontext.Value{jsontext.Value(`"me"`)}}}, managedBy: "ServiceProvider", isKept: true},
		"the provider, by a place":   {owner: "aws", inputs: map[string]plan.Binding{"Region": {From: plan.FromScanUnit, Path: "Region"}}, managedBy: "ServiceProvider"},
		"another account":            {owner: other, managedBy: "OtherAccount", ownerId: other},
		"a vendor's account":         {owner: vendor, managedBy: "OtherAccount", ownerId: vendor, ownerName: "Pets Inc"},
		"an account of the provider": {owner: ofAWS, managedBy: "ServiceProvider", ownerId: ofAWS, ownerName: "Zoo"},
	} {
		inArn, inMember := cages(), cages()
		inArn.OwnerInArn, inMember.Owner = true, "Of.Id"
		inArn.List.Inputs, inMember.List.Inputs = test.inputs, test.inputs
		items := map[*plan.Plan]engine.Object{inArn: {"Arn": "arn:aws:zoo::" + test.owner + ":cage/leo"}, inMember: {"Arn": leoArn, "Of": engine.Object{"Id": test.owner}}}
		for p, item := range items {
			env := engine.Env{
				Unit: plugin.Unit{SubAccountId: account, RegionId: "us-east-1"}, Classify: classify,
				Calls: func(string, string) engine.Call {
					return func(context.Context, engine.Object, string) (engine.Object, string, error) {
						return listed(item), "", nil
					}
				},
				OwnerOf: func(id string) (string, bool) {
					return map[string]string{vendor: "Pets Inc", ofAWS: "Zoo"}[id], id == ofAWS
				},
			}
			found, _, err := scanEnv(t, p, env)
			if err != nil || len(found) != 1 {
				t.Fatalf("%s: Run gave %+v and the error %v, want one cage", name, found, err)
			}
			got := found[0]
			if got.ManagedBy != test.managedBy || got.OwnerAccountId != test.ownerId || got.OwnerAccountName != test.ownerName || got.KeepIfReferenced == test.isKept {
				t.Errorf("%s, in the ARN %t: Run gave ManagedBy %q, OwnerAccountId %q, OwnerAccountName %q and KeepIfReferenced %t, want %q, %q, %q and %t",
					name, p == inArn, got.ManagedBy, got.OwnerAccountId, got.OwnerAccountName, got.KeepIfReferenced, test.managedBy, test.ownerId, test.ownerName, !test.isKept)
			}
		}
	}
	if got, err := one(t, cages(), engine.Object{"Arn": "arn:aws:zoo::aws:cage/leo"}, nil); err != nil || got.ManagedBy != "" {
		t.Errorf("a type whose ARN names no owner gave ManagedBy %q and the error %v, want none", got.ManagedBy, err)
	}
}

// TestBuiltId covers the row "ResourceId" of the generation table of the design, for an item with
// no ARN.
func TestBuiltId(t *testing.T) {
	t.Parallel()

	for name, one := range map[string]struct {
		format string
		item   engine.Object
		want   string
	}{
		"every part":         {format: "arn:${Partition}:zoo:${Region}:${Account}:cage/${CageId}", item: engine.Object{"Id": "C1"}, want: "arn:aws-cn:zoo:us-east-1:" + account + ":cage/C1"},
		"no account":         {format: "arn:${Partition}:zoo:${Region}::cage/${CageId}", item: engine.Object{"Id": "C1"}, want: "arn:aws-cn:zoo:us-east-1::cage/C1"},
		"another account's":  {format: "arn:${Partition}:zoo:${Region}:${Account}:cage/${CageId}", item: engine.Object{"Id": "C1", "OwnerId": "111122223333"}, want: "arn:aws-cn:zoo:us-east-1:111122223333:cage/C1"},
		"one of AWS":         {format: "arn:${Partition}:zoo:${Region}:${Account}:cage/${CageId}", item: engine.Object{"Id": "C1", "OwnerId": "AWS"}, want: "arn:aws-cn:zoo:us-east-1:aws:cage/C1"},
		"an item without it": {format: "arn:${Partition}:zoo:::cage/${CageId}", item: engine.Object{"Name": "leo"}},
		"a part of no text":  {format: "arn:${Partition}:zoo:::cage/${CageId}", item: engine.Object{"Id": int64(1)}},
		"a part not planned": {format: "arn:${Partition}:zoo:::cage/${CageId}/${Lock}", item: engine.Object{"Id": "C1"}},
	} {
		p := cages()
		p.ResourceId = plan.ResourceId{Rule: plan.Format, Format: one.format, Parts: map[string]string{"CageId": "Id"}}
		p.Owner = "OwnerId"
		unit := plugin.Unit{PartitionId: "aws-cn", SubAccountId: account, RegionId: "us-east-1"}
		found, _, err := scanUnit(t, p, unit, &service{pages: map[string][]page{"ListCages": answer(listed(one.item))}})
		if one.want == "" {
			if !errors.Is(err, engine.ErrPlan) {
				t.Errorf("%s: Run gave the error %v, want engine.ErrPlan", name, err)
			}
			continue
		}
		if err != nil || len(found) != 1 || found[0].ResourceId != one.want {
			t.Errorf("%s: Run gave %+v and the error %v, want %q", name, found, err, one.want)
		}
	}
}

// TestDocuments covers "Embedded documents are decoded" in the design.
func TestDocuments(t *testing.T) {
	t.Parallel()

	const encoded = "%7B%22Statement%22%3A%5B%7B%22Action%22%3A%22zoo%3AFeed%22%2C%22Max%22%3A12345678901234567890.10%7D%5D%7D"
	get := read("GetCage", nil)
	get.Documents = []string{"Policy", "Cage.Policy", "Locks[*].Policy", "Absent.Policy"}
	answered := engine.Object{
		"Policy": encoded, "Cage": engine.Object{"Policy": `{"Id": "100%"}`},
		"Locks": []engine.Value{engine.Object{"Policy": "<xml/>"}, engine.Object{"Policy": `["a"]`}, engine.Object{"Policy": "50%"}, engine.Object{}},
	}
	got, err := one(t, cages(get), leo(), answered)
	const want = `{"Arn":"` + leoArn + `","GetCage":{"Cage":{"Policy":{"Id":"100%"}},"Locks":[{"Policy":"<xml/>"},{"Policy":"[\"a\"]"},{"Policy":"50%"},{}],` +
		`"Policy":{"Statement":[{"Action":"zoo:Feed","Max":12345678901234567890.10}]}},"Name":"leo"}`
	if err != nil || string(got.Properties) != want {
		t.Errorf("Run gave the properties\n%s\nand the error %v, want\n%s", got.Properties, err, want)
	}

	const role = "arn:aws:iam::" + account + ":role/keeper"
	got, err = one(t, cages(get), leo(), engine.Object{"Policy": `{"Max": 12345678901234567890, "Statement": [{"Principal": {"AWS": "` + role + `"}}]}`})
	edges := []plugin.Relationship{{RelationshipType: "References", PropertyPath: "GetCage.Policy.Statement[*].Principal.AWS", TargetResourceId: role}}
	if err != nil || !slices.Equal(got.Relationships, edges) || !strings.Contains(string(got.Properties), `"Max":12345678901234567890,`) {
		t.Errorf("Run gave the edges %+v, the properties %s and the error %v, want %+v and the number with all its digits", got.Relationships, got.Properties, err, edges)
	}
	for _, wrong := range []engine.Object{{"Policy": int64(1)}, {"Cage": "x"}, {"Locks": []engine.Value{"x"}}} {
		if _, err := one(t, cages(get), leo(), wrong); !errors.Is(err, engine.ErrPlan) {
			t.Errorf("the answer %v gave the error %v, want engine.ErrPlan", wrong, err)
		}
	}
}

// TestReferences covers "Relationships" in part 3 of the same part of the design: an edge for
// each text that is the ARN of another resource, with a path that the core can read.
func TestReferences(t *testing.T) {
	t.Parallel()

	const role = "arn:aws:iam::" + account + ":role/keeper"
	item := engine.Object{
		"Arn": leoArn, "Role": role, "Keepers": []engine.Value{role, role, mayaArn},
		"Locks": []engine.Value{engine.Object{"By": role}},
		"Notes": engine.Object{"aws:SourceArn": role, "2nd": role, "": role, "Größe": role, "of_3": role},
		"No": []engine.Value{
			"leo", "arn:aws:s3:::food/*", "arn:aws:iam::" + account + ":user/${aws:username}", "arn:aws:zoo::1:cage/?", "see " + role, role + " and more",
			"arn:aws:zoo:x", "arn:aws:zoo:::", "arn::zoo:::x", "arn:aws::::x", "urn:aws:zoo:::x", role + "\n",
		},
	}
	got, err := one(t, cages(), item, nil)
	var edges []string
	for _, edge := range got.Relationships {
		if edge.RelationshipType != "References" {
			t.Errorf("an edge has the type %q, want References", edge.RelationshipType)
		}
		edges = append(edges, edge.PropertyPath+" "+edge.TargetResourceId)
	}
	want := []string{
		"Keepers[*] " + role, "Keepers[*] " + mayaArn, "Locks[*].By " + role, `Notes."" ` + role, `Notes."2nd" ` + role, `Notes."Größe" ` + role,
		`Notes."aws:SourceArn" ` + role, "Notes.of_3 " + role, "Role " + role,
	}
	slices.Sort(edges)
	slices.Sort(want)
	if err != nil || !slices.Equal(edges, want) {
		t.Errorf("Run gave the edges %q and the error %v, want %q", edges, err, want)
	}
}

// TestReferencesByUniqueId covers the other half of the same part: an edge for the value at each
// reference path of the plan, as AWS gives it, but for the resource's own unique ID.
func TestReferencesByUniqueId(t *testing.T) {
	t.Parallel()

	const role = "arn:aws:iam::" + account + ":role/keeper"
	each := read("GetCage", map[string]plan.Binding{"Lock": {From: plan.FromEachValue, Values: []jsontext.Value{jsontext.Value(`"a"`), jsontext.Value(`"b"`)}}})
	p := cages(each)
	p.UniqueId = "CageId"
	p.References = []string{"GetCage.VpcId", "Home.VpcId", "MotherId", "RoleId", "Spare", "VpcIds[*]", "Way"}
	p.Placeholders = []string{"local"}
	item := engine.Object{
		"Arn": leoArn, "Name": "leo", "CageId": "cage-1", "MotherId": "cage-1", "RoleId": role, "OtherId": "vpc-9", "Way": "local", "Spare": "vpc-5, vpc-6,alias/a", "VpcIds": []engine.Value{"vpc-1", "vpc-2", "vpc-1", ""},
		"Home": engine.Object{"VpcId": "vpc-1"},
	}
	found, _, err := scan(t, p, &service{pages: map[string][]page{
		"ListCages": answer(listed(item)), "GetCage Lock=a Name=leo": answer(engine.Object{"VpcId": "vpc-3"}), "GetCage Lock=b Name=leo": answer(engine.Object{"VpcId": "cage-1"}),
	}})
	if err != nil || len(found) != 1 {
		t.Fatalf("the scan gave %d resources and the error %v, want one", len(found), err)
	}
	var edges []string
	for _, edge := range found[0].Relationships {
		edges = append(edges, edge.RelationshipType+" "+edge.PropertyPath+" "+edge.TargetResourceId)
	}
	want := []string{
		"References GetCage[*].VpcId vpc-3", "References Home.VpcId vpc-1", "References RoleId " + role, "References Spare vpc-5", "References Spare vpc-6",
		"References VpcIds[*] vpc-1", "References VpcIds[*] vpc-2",
	}
	slices.Sort(edges)
	if !slices.Equal(edges, want) {
		t.Errorf("Run gave the edges %q, want %q", edges, want)
	}
}

// TestCheck covers the plans that the engine refuses, because they ask for more than it does.
func TestCheck(t *testing.T) {
	t.Parallel()

	get := read("GetCage", map[string]plan.Binding{"Arn": {From: plan.FromResourceId}, "Lock": {From: plan.FromRead, Operation: "ListLocks", Items: "Locks"}})
	fine := func() *plan.Plan {
		p := cages(get)
		p.List.Inputs = map[string]plan.Binding{"Scope": {From: plan.FromEachSet}}
		return p
	}
	if err := engine.Check(fine()); err != nil {
		t.Errorf("Check gave the error %v for a plan that the engine carries out", err)
	}
	for name, change := range map[string]func(*plan.Plan){
		"no rule for the ID":     func(p *plan.Plan) { p.ResourceId.Rule = "" },
		"an input of each value": func(p *plan.Plan) { p.List.Inputs["House"] = plan.Binding{From: plan.FromEachValue} },
		"a read with a value of a call that the list call does not make": func(p *plan.Plan) {
			call := &plan.List{Operation: "ListKinds"}
			p.List.Inputs["Kind"] = plan.Binding{From: plan.FromCall, Path: "Kind", Call: call}
			p.Reads = []plan.Call{read("GetCage", map[string]plan.Binding{"A": {From: plan.FromCall, Path: "Size", Call: call}})}
		},
		"a read of the whole item": func(p *plan.Plan) {
			p.Reads = []plan.Call{read("GetCage", map[string]plan.Binding{"A": {From: plan.FromItem}})}
		},
	} {
		p := fine()
		change(p)
		if err := engine.Check(p); !errors.Is(err, engine.ErrPlan) {
			t.Errorf("Check of a plan with %s gave the error %v, want engine.ErrPlan", name, err)
		}
	}
}

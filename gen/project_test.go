package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/gen/hints"
	"github.com/icearp/disco-aws/gen/lock"
	"github.com/icearp/disco-aws/gen/planner"
	"github.com/icearp/disco-aws/gen/published"
	"github.com/icearp/disco-aws/gen/smithy"
	"github.com/icearp/disco-aws/internal/plan"
)

// The files of a made-up repository, whose one service has one type.
const (
	zooModel = `{"shapes": {
		"zoo#Zoo": {"type": "service", "traits": {"aws.auth#sigv4": {"name": "zoo"}}},
		"zoo#ListCages": {"type": "operation", "input": {"target": "smithy.api#Unit"}, "output": {"target": "zoo#Answer"}},
		"zoo#Answer": {"type": "structure", "members": {"Cages": {"target": "zoo#Cages"}}},
		"zoo#Cages": {"type": "list", "member": {"target": "zoo#Cage"}},
		"zoo#Cage": {"type": "structure", "members": {"Arn": {"target": "smithy.api#String"}}}}}`
	zooReference = `{"Name": "zoo", "Actions": [{"Name": "ListCages"}], "Resources": [{"Name": "cage"}]}`
	zooSchema    = `{"typeName": "AWS::Zoo::Cage", "handlers": {"list": {"permissions": ["zoo:ListCages"]}}}`
	zooEndpoints = `{"partitions": [{"partition": "aws"}]}`
)

// newProject returns a made-up repository with its inputs, its hints and its list.
func newProject(t *testing.T) project {
	t.Helper()

	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	entry, err := writer.Create("cage.json")
	if err == nil {
		_, err = entry.Write([]byte(zooSchema))
	}
	if err = errors.Join(err, writer.Close()); err != nil {
		t.Fatalf("make the archive of the schemas: %v", err)
	}
	p := project{root: t.TempDir(), services: []planner.Service{{Namespace: "AWS::Zoo::", Prefix: "zoo"}}}
	inputs := map[string]string{
		"CloudformationSchema.zip": archive.String(), "accounts.yaml": "- name: 'Pets Inc'\n  accounts: ['111122223333']\n", "endpoints.json": zooEndpoints, "models/zoo.json": zooModel, "service-reference/zoo.json": zooReference,
	}
	for name, text := range inputs {
		p.put(t, "gen/inputs/"+name, text)
	}
	p.putList(t, inputs)
	p.put(t, "gen/hints/hints.json", "[]")
	p.put(t, "gen/hints/deny-secret-reads.json", "[]")
	p.put(t, "gen/hints/deny-reads-that-write.json", "[]")
	return p
}

// putList writes the list of some inputs, by their names and content.
func (p project) putList(t *testing.T, inputs map[string]string) {
	t.Helper()

	var list []lock.Input
	for name, content := range inputs {
		sum := sha256.Sum256([]byte(content))
		input := lock.Input{Name: name, Source: "https://example.com/" + name, Fetched: "2026-12-03", Sha256: hex.EncodeToString(sum[:])}
		if strings.HasPrefix(name, "models/") {
			input.Module, input.Version, input.Fetched = "github.com/example/sdk/service/zoopackage", "v1.2.3", ""
			input.Source = "https://raw.githubusercontent.com/example/sdk/service/zoopackage/v1.2.3/zoo.json"
		}
		list = append(list, input)
	}
	slices.SortFunc(list, func(a, b lock.Input) int { return strings.Compare(a.Name, b.Name) })
	text, err := json.Marshal(list)
	if err != nil {
		t.Fatalf("write the list: %v", err)
	}
	p.put(t, listPath, string(text))
}

// put writes a file of the repository.
func (p project) put(t *testing.T, name, text string) {
	t.Helper()

	at := filepath.Join(p.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(at), 0o750); err != nil {
		t.Fatalf("make a folder: %v", err)
	}
	if err := os.WriteFile(at, []byte(text), 0o600); err != nil {
		t.Fatalf("write a file: %v", err)
	}
}

// TestRun covers "Part 2: the generator's stages" and "Plans as files" in the design: a run
// writes the plans of each API service, which has the name of its package in the SDK, and the
// report.
func TestRun(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	var out strings.Builder
	if err := p.run(t.Context(), &out); err != nil || out.String() == "" {
		t.Fatalf("run said %q and gave the error %v, want a line and no error", out.String(), err)
	}
	var plans []plan.Plan
	p.read(t, "internal/services/zoopackage/plans.json", &plans)
	if len(plans) != 1 || plans[0].Type != "AWS::Zoo::Cage" || plans[0].List.Service != "zoopackage" || plans[0].ResourceId.Path != "Arn" {
		t.Errorf("run wrote the plans %+v, want one of the cage", plans)
	}
	var coverage plugin.Coverage
	p.read(t, "internal/services/coverage.json", &coverage)
	if !slices.Equal(coverage.Types, []string{"AWS::Zoo::Cage"}) || !strings.HasSuffix(coverage.List, "2026-12-03") {
		t.Errorf("run wrote the coverage %+v, want the cage in a list of 2026-12-03", coverage)
	}
	var report planner.Report
	p.read(t, reportPath, &report)
	if !slices.Equal(report.Actions, []string{"zoo:ListCages"}) {
		t.Errorf("run wrote a report with the actions %q, want zoo:ListCages", report.Actions)
	}
}

// TestRunThatWritesCode covers "Emit" in part 2 of the same part of the design: a service
// whose code is written has its Go files beside its plans, and is in the list of services.
func TestRunThatWritesCode(t *testing.T) {
	t.Parallel()

	p := newProject(t)
	p.written = []string{"zoopackage"}
	if err := p.run(t.Context(), io.Discard); err != nil {
		t.Fatalf("run gave the error %v", err)
	}
	for _, name := range []string{"zoopackage/calls.go", "zoopackage/plans.json", "zoopackage/register.go", "zoopackage/shapes.go", "services.go"} {
		if _, err := os.Stat(filepath.Join(p.root, "internal", "services", filepath.FromSlash(name))); err != nil {
			t.Errorf("run did not write %s: %v", name, err)
		}
	}
}

// read decodes a JSON file of the repository.
func (p project) read(t *testing.T, name string, into any) {
	t.Helper()

	text, err := os.ReadFile(filepath.Join(p.root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("read a file: %v", err)
	}
	if err := json.Unmarshal(text, into); err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
}

// TestRunThatStops covers the same, and "When the generator stops" in part 4 of the same
// part of the design: a run that cannot plan writes nothing.
func TestRunThatStops(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		change func(*testing.T, project)
		want   error
	}{
		{"AnInputThatIsAnother", withFile("gen/inputs/endpoints.json", "{}"), lock.ErrOtherFile},
		{"AListThatCannotBeUsed", withFile(listPath, "[]"), lock.ErrBadLock},
		{"NoList", without(listPath), errNoRoot},
		{"AnInputWithAnUnknownName", withInput("notes.txt", "a"), errUnknownInput},
		{"ABadModel", withInput("models/zoo.json", "{}"), smithy.ErrBadModel},
		{"ABadReference", withInput("service-reference/zoo.json", "{}"), published.ErrBadFile},
		{"ABadArchive", withInput("CloudformationSchema.zip", "a"), zip.ErrFormat},
		{"BadAccounts", withInput("accounts.yaml", "a"), published.ErrBadAccounts},
		{"BadEndpoints", withInput("endpoints.json", "{}"), published.ErrBadFile},
		{"BadHints", withFile("gen/hints/hints.json", "{}"), hints.ErrBadHints},
		{"ABadDenyList", withFile("gen/hints/deny-reads-that-write.json", "{}"), hints.ErrBadHints},
		{"NoDenyList", without(hintsPath, "deny-secret-reads.json"), fs.ErrNotExist},
		{"NoInputForTheService", withInput("service-reference/zoo.json", `{"Name": "farm", "Actions": [{"Name": "ListBarns"}]}`), planner.ErrInputs},
		{"APlansFileThatIsLeft", withFile("internal/services/farm/plans.json", "[]"), errStale},
		{"CodeThatIsLeft", withFile("internal/services/zoopackage/calls.go", "package zoopackage"), errStale},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			p := newProject(t)
			one.change(t, p)
			var out strings.Builder
			if err := p.run(t.Context(), &out); !errors.Is(err, one.want) || out.String() != "" {
				t.Errorf("run said %q and gave the error %v, want nothing and %v", out.String(), err, one.want)
			}
			if _, err := os.Stat(filepath.Join(p.root, reportPath)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the run left a report: %v", err)
			}
		})
	}
}

// withFile returns a change that writes a file.
func withFile(name, text string) func(*testing.T, project) {
	return func(t *testing.T, p project) {
		t.Helper()
		p.put(t, name, text)
	}
}

// without returns a change that removes the file at a path.
func without(parts ...string) func(*testing.T, project) {
	return func(t *testing.T, p project) {
		t.Helper()

		if err := os.Remove(filepath.Join(p.root, filepath.Join(parts...))); err != nil {
			t.Fatalf("remove a file: %v", err)
		}
	}
}

// withInput returns a change that puts another content in the place of an input, or adds an
// input, and lists it.
func withInput(name, text string) func(*testing.T, project) {
	return func(t *testing.T, p project) {
		t.Helper()

		p.put(t, "gen/inputs/"+name, text)
		inputs := map[string]string{name: text}
		for _, other := range []string{"CloudformationSchema.zip", "endpoints.json", "models/zoo.json", "service-reference/zoo.json"} {
			content, err := os.ReadFile(filepath.Join(p.root, inputsPath, filepath.FromSlash(other)))
			if err != nil {
				t.Fatalf("read an input: %v", err)
			}
			inputs[other] = string(content)
		}
		p.putList(t, inputs)
	}
}

// TestTheInputsAreOfTheModulesInUse covers "at the SDK version that go.mod pins" in the
// design's table of what the generator reads: each input that belongs to a module is of the
// version which the plugin is built with.
func TestTheInputsAreOfTheModulesInUse(t *testing.T) {
	t.Parallel()

	pinned, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := repository("..").list()
	if err != nil {
		t.Fatalf("list gave the error %v", err)
	}
	for _, input := range inputs {
		if input.Module != "" && !strings.Contains(string(pinned), "\t"+input.Module+" "+input.Version+"\n") {
			t.Errorf("%s is of %s %s, and go.mod has another version. Raise the two together", input.Name, input.Module, input.Version)
		}
	}
}

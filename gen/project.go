package main

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/icearp/disco-aws/gen/emit"
	"github.com/icearp/disco-aws/gen/lock"
	"github.com/icearp/disco-aws/gen/planner"
	"github.com/icearp/disco-aws/internal/plan"
)

var (
	// errNoRoot is the error of a run that is not in the root of the repository.
	errNoRoot = errors.New("there is no gen/inputs.lock here. Run the generator from the root of the repository, as \"go run ./gen\"")

	// errStale is the error of a file that is no longer generated.
	errStale = errors.New("a file is there that the generator does not write any more. Remove it")
)

// The places of the files, below the root of the repository.
const (
	listPath   = "gen/inputs.lock"
	inputsPath = "gen/inputs"
	hintsPath  = "gen/hints"
	reportPath = "gen/report.json"

	// These two are next to services.go, which embeds them.
	accountsPath = "internal/services/accounts.json"
	coveragePath = "internal/services/coverage.json"

	plansFolder = "internal/services"
	plansName   = "plans.json"
)

// project is a checkout of the repository that the generator reads and writes.
type project struct {
	root     string
	client   *http.Client
	services []planner.Service

	// written are the API services whose Go code is written, by the name of their package in
	// the SDK. The plans of the others are written without code.
	written []string
}

// file is a generated file: its path below the root, with slashes, and its content.
type file struct {
	path string
	text []byte
}

// run generates the files, writes them, and says on out what it wrote.
func (p project) run(ctx context.Context, out io.Writer) error {
	files, err := p.generate(ctx)
	if err != nil {
		return err
	}
	stale, err := p.stale(files)
	if err != nil {
		return err
	}
	if len(stale) > 0 {
		return fmt.Errorf("%w: %s", errStale, strings.Join(stale, ", "))
	}
	for _, one := range files {
		if err := p.write(one); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(out, "Wrote %d files. %s sums the plans up.\n", len(files), reportPath); err != nil {
		return fmt.Errorf("write to the output: %w", err)
	}
	return nil
}

// generate returns the generated files, in the order of their paths. It writes none of them.
func (p project) generate(ctx context.Context) ([]file, error) {
	in, err := p.inputs(ctx)
	if err != nil {
		return nil, err
	}
	plans, report, err := planner.Run(in)
	if err != nil {
		return nil, fmt.Errorf("plan the resource types: %w", err)
	}
	coverage, err := planner.Cover(in, plans, report)
	if err != nil {
		return nil, fmt.Errorf("compare the plans with AWS's list of resource types: %w", err)
	}
	byService := map[string][]plan.Plan{}
	for _, one := range plans {
		byService[one.List.Service] = append(byService[one.List.Service], one)
	}
	values := map[string]any{reportPath: report, accountsPath: in.Accounts, coveragePath: coverage}
	for service, some := range byService {
		values[path.Join(plansFolder, service, plansName)] = some
	}
	files, err := p.code(in, plans)
	if err != nil {
		return nil, err
	}
	for at, value := range values {
		text, err := asJSON(value)
		if err != nil {
			return nil, err
		}
		files = append(files, file{path: at, text: text})
	}
	slices.SortFunc(files, func(a, b file) int { return strings.Compare(a.path, b.path) })
	return files, nil
}

// code returns the Go files of the services whose code is written.
func (p project) code(in planner.Inputs, plans []plan.Plan) ([]file, error) {
	carriedOut := slices.DeleteFunc(slices.Clone(plans), func(one plan.Plan) bool {
		return !slices.Contains(p.written, one.List.Service)
	})
	texts, err := emit.Files(in.Models, carriedOut)
	if err != nil {
		return nil, fmt.Errorf("write the Go code: %w", err)
	}
	files := make([]file, 0, len(texts))
	for _, one := range texts {
		files = append(files, file{path: path.Join(plansFolder, one.Path), text: one.Text})
	}
	return files, nil
}

// asJSON returns a value as indented JSON. The same value always gives the same bytes.
func asJSON(value any) ([]byte, error) {
	text, err := json.Marshal(value, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return nil, fmt.Errorf("write the plans as JSON: %w", err)
	}
	return append(text, '\n'), nil
}

// stale returns the paths of the files below the folders of the services that are not among
// the generated ones.
func (p project) stale(files []file) ([]string, error) {
	found, err := fs.Glob(os.DirFS(p.root), path.Join(plansFolder, "*", "*"))
	if err != nil {
		return nil, fmt.Errorf("look for generated files: %w", err)
	}
	return slices.DeleteFunc(found, func(name string) bool {
		return slices.ContainsFunc(files, func(one file) bool { return one.path == name })
	}), nil
}

// write writes a generated file.
func (p project) write(one file) error {
	at := filepath.Join(p.root, filepath.FromSlash(one.path))
	if err := os.MkdirAll(filepath.Dir(at), 0o750); err != nil {
		return fmt.Errorf("make the folder of a generated file: %w", err)
	}
	if err := os.WriteFile(at, one.text, 0o600); err != nil {
		return fmt.Errorf("write a generated file: %w", err)
	}
	return nil
}

// list returns the entries of the list of inputs.
func (p project) list() ([]lock.Input, error) {
	inputs, err := lock.Read(filepath.Join(p.root, listPath))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %w", errNoRoot, err)
	}
	if err != nil {
		return nil, fmt.Errorf("get the inputs: %w", err)
	}
	return inputs, nil
}

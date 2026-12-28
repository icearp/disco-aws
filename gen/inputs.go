package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/icearp/disco-aws/gen/hints"
	"github.com/icearp/disco-aws/gen/lock"
	"github.com/icearp/disco-aws/gen/planner"
	"github.com/icearp/disco-aws/gen/published"
	"github.com/icearp/disco-aws/gen/smithy"
)

// errUnknownInput is the error of an input whose name does not say what it is.
var errUnknownInput = errors.New("the name of the input is not one that the generator knows")

// inputs gets the files that the list names, and reads them and the hints.
func (p project) inputs(ctx context.Context) (planner.Inputs, error) {
	in := planner.Inputs{Services: p.services}
	list, err := p.list()
	if err != nil {
		return in, err
	}
	folder := lock.Folder{Dir: filepath.Join(p.root, inputsPath), Client: p.client}
	for _, input := range list {
		at, err := folder.Path(ctx, input)
		if err != nil {
			return in, fmt.Errorf("get the inputs: %w", err)
		}
		text, err := os.ReadFile(at) //nolint:gosec // a file of the list, below the folder of inputs
		if err != nil {
			return in, fmt.Errorf("read an input: %w", err)
		}
		if err := addInput(&in, input, text); err != nil {
			return in, fmt.Errorf("read the input %s: %w", input.Name, err)
		}
	}
	return in, p.addHints(&in)
}

// addInput reads one input. The place of its name says what it is.
func addInput(in *planner.Inputs, input lock.Input, text []byte) error {
	switch folder, name := path.Split(input.Name); {
	case folder == "models/":
		// A service has the name of its package in the SDK, which is the last part of its
		// module's path.
		model, err := smithy.Read(path.Base(input.Module), text)
		in.Models = append(in.Models, model)
		return err //nolint:wrapcheck // the caller adds the name of the input
	case folder == "service-reference/":
		reference, err := published.ReadReference(text)
		in.References = append(in.References, reference)
		return err //nolint:wrapcheck // the caller adds the name of the input
	case name == "CloudformationSchema.zip":
		return addSchemas(in, input, text)
	case name == "endpoints.json":
		endpoints, err := published.ReadEndpoints(text)
		in.Global, in.Regions = endpoints.Global, endpoints.Regions
		return err //nolint:wrapcheck // the caller adds the name of the input
	case name == "accounts.yaml":
		accounts, err := published.ReadAccounts(text)
		in.Accounts = accounts
		return err //nolint:wrapcheck // the caller adds the name of the input
	default:
		return errUnknownInput
	}
}

// addSchemas reads the schemas of the planned services from the archive of all of them, and the
// names of all types. AWS gives the archive no version, so the day it was fetched names it.
func addSchemas(in *planner.Inputs, input lock.Input, text []byte) error {
	archive, err := zip.NewReader(bytes.NewReader(text), int64(len(text)))
	if err != nil {
		return fmt.Errorf("open the archive: %w", err)
	}
	namespaces := make([]string, 0, len(in.Services))
	for _, service := range in.Services {
		namespaces = append(namespaces, service.Namespace)
	}
	in.TypeList = "the CloudFormation resource types of us-east-1 on " + input.Fetched
	in.Schemas, in.Types, err = published.ReadSchemas(archive, namespaces)
	return err //nolint:wrapcheck // the caller adds the name of the input
}

// addHints reads the hints and the two deny-lists.
func (p project) addHints(in *planner.Inputs) error {
	folder := filepath.Join(p.root, hintsPath)
	text, err := os.ReadFile(filepath.Join(folder, "hints.json")) //nolint:gosec // a fixed place in the repository
	if err != nil {
		return fmt.Errorf("read the hints: %w", err)
	}
	if in.Hints, err = hints.Read(text); err != nil {
		return fmt.Errorf("read the hints: %w", err)
	}
	for _, name := range []string{"deny-secret-reads.json", "deny-reads-that-write.json"} {
		text, err := os.ReadFile(filepath.Join(folder, name)) //nolint:gosec // a fixed place in the repository
		if err != nil {
			return fmt.Errorf("read a deny-list: %w", err)
		}
		denied, err := hints.ReadDenied(text)
		if err != nil {
			return fmt.Errorf("read the deny-list %s: %w", name, err)
		}
		in.Denied = append(in.Denied, denied...)
	}
	return nil
}

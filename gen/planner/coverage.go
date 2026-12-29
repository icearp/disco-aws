package planner

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/plan"
)

// ErrNotAccounted is the error of a resource type of a planned service that neither a plan nor
// the report on the plans says anything about.
var ErrNotAccounted = errors.New("nothing says what became of the resource type")

// Cover compares the plans with CloudFormation's list of resource types. It gives
// [ErrNotAccounted] where a type of a planned service has no plan, is in no other type and is
// no known gap.
func Cover(in Inputs, plans []plan.Plan, report Report) (*plugin.Coverage, error) {
	planned := map[string]bool{}
	foundIn := map[string]string{}
	for _, one := range plans {
		planned[one.Type] = true
		for _, merged := range one.Merges {
			foundIn[merged] = one.Type
		}
	}
	for name, part := range report.Parts {
		of := part.Of
		// A part can be in a type that is a part itself. The planner has no circle of them.
		for !planned[of] && report.Parts[of].Of != "" {
			of = report.Parts[of].Of
		}
		foundIn[name] = of
	}
	var errs []error
	for _, name := range in.Types {
		inScope := slices.ContainsFunc(in.Services, func(service Service) bool { return strings.HasPrefix(name, service.Namespace) })
		if inScope && !planned[name] && !planned[foundIn[name]] && report.Gaps[name] == "" {
			errs = append(errs, fmt.Errorf("%w: %s", ErrNotAccounted, name))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	leftOut := map[string]bool{}
	for _, denied := range in.Denied {
		leftOut[denied.Operation] = true
	}
	return &plugin.Coverage{
		List: in.TypeList, Types: in.Types, FoundIn: foundIn, Gaps: maps.Clone(report.Gaps),
		Hints:   int32(len(in.Hints)), //nolint:gosec // they are written by hand
		LeftOut: sortedKeys(leftOut),
	}, nil
}

package aws

import (
	"context"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/engine"
	"github.com/icearp/disco-aws/internal/plan"
)

// ErrOption is the error of an option that the descriptor does not have.
var ErrOption = errOption

// MaxPolicy is the limit on the size of a policy.
const MaxPolicy = maxPolicy

// Classify sorts an error of a call.
func Classify(operation string, err error) (engine.Outcome, error) { return classify(operation, err) }

// Kept returns what is kept of a listed resource of a type for its children among some plans.
func Kept(plans map[string]*plan.Plan, resourceType string, one engine.Listed) engine.Listed {
	return newFamily(plans).needs[resourceType].part(one)
}

// Named returns the IDs that a plan reads by, when one resource of each type was listed. cut is
// the type whose unit did not list all, or empty.
func Named(plans map[string]*plan.Plan, byId *plan.ById, listed map[string]engine.Listed, cut string) (ids []string, whole bool) {
	f, unit := newFamily(plans), plugin.Unit{RegionId: "us-east-1"}
	for resourceType, one := range listed {
		found := listing{whole: resourceType != cut}
		f.needs[resourceType].take(&found, one)
		f.put(unit, resourceType, found)
	}
	return f.named(unit, byId)
}

// Policies returns the policy documents that allow some actions.
func Policies(actions []string) []string { return policies(actions) }

// NewWith returns the provider with a configuration in place of the one of this computer.
func NewWith(load func(ctx context.Context, profile string) (sdk.Config, error)) plugin.Provider {
	return provider{load: load}
}

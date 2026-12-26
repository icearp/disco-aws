package aws

import (
	"context"
	"iter"
	"time"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/servicequotas"
	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/engine"
	"github.com/icearp/disco-aws/internal/plan"
)

// LoadConfig returns the SDK's configuration for a profile.
func LoadConfig(ctx context.Context, profile string) (sdk.Config, error) {
	return loadConfig(ctx, profile)
}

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

// Quotas sends the quotas of a unit, as a list call and a call for a metric answer.
func Quotas(ctx context.Context, unit plugin.Unit, list servicequotas.ListServiceQuotasAPIClient, measure Measure, now time.Time) iter.Seq2[plugin.Record, error] {
	return quotaReader{list: list, measure: measure, now: func() time.Time { return now }}.collect(ctx, unit)
}

// Measure is a call for a metric.
type Measure func(context.Context, *cloudwatch.GetMetricStatisticsInput, ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricStatisticsOutput, error)

// QuotaServices returns the services whose quotas are collected.
func QuotaServices() []string { return quotaServices() }

// Policies returns the policy documents that allow some actions.
func Policies(actions []string) []string { return policies(actions) }

// NewWith returns the provider with a configuration in place of the one of this computer.
func NewWith(load func(ctx context.Context, profile string) (sdk.Config, error)) plugin.Provider {
	return provider{load: load}
}

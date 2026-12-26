package aws

import (
	"cmp"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"strings"
	"sync"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/account"
	"github.com/aws/aws-sdk-go-v2/service/account/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/engine"
	"github.com/icearp/disco-aws/internal/plan"
	"github.com/icearp/disco-aws/internal/services"
)

// homeRegion is the Region whose endpoints answer for the whole account, where the
// configuration names none.
const homeRegion = "us-east-1"

var (
	errNoAccount = errors.New("AWS did not say which account the credentials belong to")
	errCollector = errors.New("disco-aws has no such collector")
)

// session is one identity in one account. It is safe for use by several goroutines.
type session struct {
	config    sdk.Config
	identity  plugin.Identity
	partition string

	// plans are the plans by the ID of their collector.
	plans map[string]*plan.Plan

	// accounts are the known AWS accounts by their ID.
	accounts map[string]plan.Account

	// family is what the units listed for the units of their children.
	family *family

	// stubs are the generated stubs of each Region that was asked for, by the service and the
	// operation. mutex guards the map.
	mutex sync.Mutex
	stubs map[string]map[string]map[string]engine.Call
}

// newSession asks AWS who the credentials of a configuration belong to.
func newSession(ctx context.Context, config sdk.Config) (*session, error) {
	config.Credentials = signIn{config.Credentials}
	caller, err := sts.NewFromConfig(config).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return nil, fmt.Errorf("sign in to AWS: %w", contractError(err))
	}
	who, err := arn.Parse(sdk.ToString(caller.Arn))
	if err != nil || sdk.ToString(caller.Account) == "" {
		return nil, fmt.Errorf("sign in to AWS: %w", errors.Join(errNoAccount, err))
	}
	plans, err := readPlans(services.All())
	if err != nil {
		return nil, err
	}
	accounts := map[string]plan.Account{}
	if err := json.Unmarshal(services.Accounts(), &accounts); err != nil {
		return nil, fmt.Errorf("read the known AWS accounts: %w", err)
	}
	return &session{
		accounts: accounts, config: config, partition: who.Partition, plans: plans, family: newFamily(plans), stubs: map[string]map[string]map[string]engine.Call{},
		identity: plugin.Identity{PrincipalId: principalOf(who), SubAccountId: *caller.Account},
	}, nil
}

// readPlans returns the plans of some services by the ID of their collector. The catalog says
// which collector stores the resource type of a plan.
func readPlans(all []services.Service) (map[string]*plan.Plan, error) {
	plans := map[string]*plan.Plan{}
	for _, service := range all {
		var read []plan.Plan
		if err := json.Unmarshal(service.Plans, &read); err != nil {
			return nil, fmt.Errorf("read the plans of %s: %w", service.Name, err)
		}
		for i := range read {
			if err := engine.Check(&read[i]); err != nil {
				return nil, fmt.Errorf("read the plans of %s: %w", service.Name, err)
			}
			plans[read[i].Type] = &read[i]
		}
	}
	byCollector := map[string]*plan.Plan{}
	for _, collector := range services.Catalog() {
		byCollector[collector.CollectorId] = plans[collector.ResourceTypes[0]]
	}
	return byCollector, nil
}

// principalOf returns the ARN of the lasting identity behind a caller. For an assumed role that
// is the role, whose path AWS's answer does not have, and not the session.
func principalOf(caller arn.ARN) string {
	kind, rest, _ := strings.Cut(caller.Resource, "/")
	if kind == "assumed-role" {
		role, _, _ := strings.Cut(rest, "/")
		caller.Service, caller.Resource = "iam", "role/"+role
	}
	return caller.String()
}

// Identity returns who the credentials belong to.
func (s *session) Identity() plugin.Identity { return s.identity }

// Partitions returns the partition of the credentials. They are of no use in another.
func (s *session) Partitions(context.Context) ([]plugin.Partition, error) {
	return []plugin.Partition{{PartitionId: s.partition}}, nil
}

// SubAccounts returns the account of the credentials, with its name where the identity may
// read that.
func (s *session) SubAccounts(ctx context.Context, partition plugin.Partition) ([]plugin.SubAccount, error) {
	one := plugin.SubAccount{SubAccountId: s.identity.SubAccountId, PartitionId: partition.PartitionId}
	answer, err := account.NewFromConfig(s.config).GetAccountInformation(ctx, &account.GetAccountInformationInput{})
	if err != nil {
		err = inSession(err)
		if !errors.Is(err, plugin.ErrAccessDenied) {
			return nil, fmt.Errorf("read the account's name: %w", err)
		}
		slog.WarnContext(ctx, "The scan goes on without the account's name, because the identity may not read it. Allow it account:GetAccountInformation", "error", err)
		return []plugin.SubAccount{one}, nil
	}
	one.SubAccountName = sdk.ToString(answer.AccountName)
	return []plugin.SubAccount{one}, nil
}

// Regions returns the Regions that are enabled in the account.
func (s *session) Regions(ctx context.Context, _ plugin.SubAccount) ([]plugin.Region, error) {
	pages := account.NewListRegionsPaginator(account.NewFromConfig(s.config), &account.ListRegionsInput{
		RegionOptStatusContains: []types.RegionOptStatus{types.RegionOptStatusEnabled, types.RegionOptStatusEnabledByDefault},
	})
	var regions []plugin.Region
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list the account's Regions: %w", inSession(err))
		}
		for _, region := range page.Regions {
			regions = append(regions, plugin.Region{RegionId: sdk.ToString(region.RegionName)})
		}
	}
	return regions, nil
}

// Collect runs the plan of a collector in the scope of a scan unit, or reads its quotas.
func (s *session) Collect(ctx context.Context, unit plugin.Unit) iter.Seq2[plugin.Record, error] {
	if unit.CollectorId == regionQuotas || unit.CollectorId == globalQuotas {
		return s.collectQuotas(ctx, unit)
	}
	one := s.plans[unit.CollectorId]
	if one == nil {
		return func(yield func(plugin.Record, error) bool) {
			yield(nil, fmt.Errorf("%w: %s", errCollector, unit.CollectorId))
		}
	}
	stubs := s.stubsIn(cmp.Or(one.CallRegion, unit.RegionId, s.config.Region))
	env := engine.Env{
		Unit: unit, Classify: classify,
		Calls:   func(service, operation string) engine.Call { return stubs[service][operation] },
		Parents: func(resourceType string) ([]engine.Listed, bool) { return s.family.parents(unit, resourceType) },
		Named:   func(byId *plan.ById) ([]string, bool) { return s.family.named(unit, byId) },
		OwnerOf: s.ownerOf,
	}
	needed, isNeeded := s.family.needs[one.Type]
	if !isNeeded {
		return engine.Run(ctx, one, env)
	}
	return func(yield func(plugin.Record, error) bool) {
		var found listing
		env.Keep = func(resource engine.Listed) { needed.take(&found, resource) }
		// What was listed is of use to the children also where the unit ends early.
		defer func() { s.family.put(unit, one.Type, found) }()
		for record, err := range engine.Run(ctx, one, env) {
			_, found.whole = record.(plugin.Complete)
			if !yield(record, err) {
				return
			}
		}
	}
}

// ownerOf returns what the list of known accounts says of one.
func (s *session) ownerOf(accountId string) (name string, isProvider bool) {
	known := s.accounts[accountId]
	return known.Name, known.IsProvider
}

// stubsIn returns the stubs that call the endpoints of a Region.
func (s *session) stubsIn(region string) map[string]map[string]engine.Call {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if made, has := s.stubs[region]; has {
		return made
	}
	config := s.config.Copy()
	config.Region = region
	made := map[string]map[string]engine.Call{}
	for _, service := range services.All() {
		made[service.Name] = service.Calls(config)
	}
	s.stubs[region] = made
	return made
}

// Close ends the session, which holds nothing open.
func (s *session) Close() error { return nil }

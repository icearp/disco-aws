// Package aws is the plugin's own part of disco-aws: signing in, finding the account and its
// Regions, and running the plan of a scan unit with the generated stubs.
package aws

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"time"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/services"
)

// contractVersion is the version of the contract with the core that this build speaks.
const contractVersion = "0.1"

// profileOption is the option that names a profile of AWS's configuration files.
const profileOption = "profile"

// silence is how long the connection of a call may bring nothing. The SDK then tries the call
// again, three times in all. It has no limit of its own unless a variable of the environment
// switches it on, so one call that is never answered would hold a scan for ever. A minute is the
// default of AWS's own command line for every service, as its reference said for
// --cli-read-timeout on December 26, 2026. The SDK's own table has 15 minutes for some services,
// but it is for all of their operations, and a scan only reads.
//
// A connection that waits for its next call counts too, so a call on one that has waited for most
// of a minute can be cut early. The SDK's second try then answers it.
const silence = time.Minute

// errOption is the error of an option that the descriptor does not have.
var errOption = errors.New("disco-aws has no such option")

// provider is the plugin's [plugin.Provider].
type provider struct {
	// load returns the SDK's configuration for a profile, or for the default one where the
	// name is empty.
	load func(ctx context.Context, profile string) (sdk.Config, error)
}

// New returns the provider of AWS. Its sessions sign in as AWS's own tools do: from the
// environment, the configuration files or the machine's role.
func New() plugin.Provider { return provider{load: loadConfig} }

func loadConfig(ctx context.Context, profile string) (sdk.Config, error) {
	options := []func(*config.LoadOptions) error{
		config.WithSharedConfigProfile(profile), config.WithDefaultRegion(homeRegion),
		config.WithHTTPClient(awshttp.NewBuildableClient().WithReadTimeout(silence)),
	}
	loaded, err := config.LoadDefaultConfig(ctx, options...)
	if err != nil {
		loaded, err = loadRoleOfLogin(ctx, err, options...)
	}
	if err != nil {
		return sdk.Config{}, fmt.Errorf("read AWS's configuration: %w", err)
	}
	return loaded, nil
}

// Descriptor returns what this build can collect.
func (provider) Descriptor() plugin.Descriptor {
	catalog := append(services.Catalog(), quotaCollectors()...)
	return plugin.Descriptor{
		Key: "aws",
		// What AWS's exports have as ProviderName, the column that FOCUS had before this one, in
		// the sample data of the FinOps Foundation, read on December 24, 2026.
		ServiceProviderName: "AWS",
		ContractVersion:     contractVersion,
		Options: []plugin.Option{{
			Name: profileOption, Help: "the profile of AWS's configuration files to sign in with", Identity: true,
		}},
		Collectors: catalog,
		Transports: []string{"jsonl"},
		// With the one that no scan needs, for the check of the permissions.
		Policies: policies(slices.Sorted(slices.Values(append(actionsOf(catalog), simulateAction)))),
		Coverage: coverage(),
	}
}

// coverage returns the comparison of the catalog with AWS's list of resource types.
func coverage() *plugin.Coverage {
	var compared plugin.Coverage
	if err := json.Unmarshal(services.Coverage(), &compared); err != nil {
		panic("read the generated coverage: " + err.Error())
	}
	return &compared
}

// Open signs in and returns a session for the account that the credentials belong to.
func (p provider) Open(ctx context.Context, opts map[string]string) (plugin.Session, error) {
	for name := range opts {
		if name != profileOption {
			return nil, fmt.Errorf("%w: %s", errOption, name)
		}
	}
	loaded, err := p.load(ctx, opts[profileOption])
	if err != nil {
		return nil, err
	}
	// A nil *session in the interface would not be nil to the core.
	opened, err := newSession(ctx, loaded)
	if err != nil {
		return nil, err
	}
	return opened, nil
}

package aws

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
)

// loadRoleOfLogin loads a profile that the SDK failed to load, where that is the fault of
// https://github.com/aws/aws-sdk-go-v2/issues/3446: the SDK does not see that a source profile
// has credentials when it is signed in with "aws login". Any other failure is returned as it
// came. Remove this file when the SDK loads such a profile.
//
// The SDK does see a command that gives credentials, and where a profile has both, it uses the
// login. So the profile is loaded again with such a command added to its source profile. The
// command is never run. A profile that is its own source profile still fails, because the SDK
// refuses a command beside source_profile; the error then has both failures.
func loadRoleOfLogin(ctx context.Context, failure error, options ...func(*config.LoadOptions) error) (loaded sdk.Config, err error) {
	refused, is := errors.AsType[config.SharedConfigAssumeRoleError](failure)
	if !is || refused.Err != nil {
		return sdk.Config{}, failure
	}
	environment, err := config.NewEnvConfig()
	if err != nil {
		return sdk.Config{}, errors.Join(failure, err)
	}
	added, err := writeTemporary("[" + refused.Profile + "]\ncredential_process = disco-aws-never-runs-this\n")
	if err != nil {
		return sdk.Config{}, errors.Join(failure, err)
	}
	defer func() { err = errors.Join(err, os.Remove(added)) }()

	own := cmp.Or(environment.SharedCredentialsFile, config.DefaultSharedCredentialsFilename())
	loaded, err = config.LoadDefaultConfig(ctx, append(options, config.WithSharedCredentialsFiles([]string{own, added}))...)
	if err != nil {
		return sdk.Config{}, errors.Join(failure, err)
	}
	// A source profile with no credentials at all fails in the same words.
	if !slices.ContainsFunc(loaded.ConfigSources, isRoleOfLogin) {
		return sdk.Config{}, failure
	}
	return loaded, nil
}

// isRoleOfLogin reports whether a source of the SDK's configuration is a profile whose last
// source profile is signed in with "aws login".
func isRoleOfLogin(source any) bool {
	profile, is := source.(config.SharedConfig)
	if !is {
		return false
	}
	last := &profile
	for last.Source != nil {
		last = last.Source
	}
	return last.LoginSession != ""
}

// writeTemporary writes text to a new file that only this user can read, and returns its path.
func writeTemporary(text string) (path string, err error) {
	file, err := os.CreateTemp("", "disco-aws-")
	if err != nil {
		return "", fmt.Errorf("make a temporary file: %w", err)
	}
	_, err = file.WriteString(text)
	if err = errors.Join(err, file.Close()); err != nil {
		return "", fmt.Errorf("write a temporary file: %w", errors.Join(err, os.Remove(file.Name())))
	}
	return file.Name(), nil
}

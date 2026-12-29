package aws

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/internal/services"
)

// simulateAction is the IAM action of the question whether an identity has some permissions.
const simulateAction = "iam:SimulatePrincipalPolicy"

// limits says what an answer of AWS's policy simulator leaves out, by its documentation as read
// on December 27, 2026: "The policy simulator results can differ from your live Amazon Web
// Services environment", and resource control policies "are not supported". Of the values that a
// condition needs and the simulator was not given, it names those of "identity-based and
// resource-based policies" alone.
func limits() []string {
	return []string{
		"AWS's policy simulator answered, and its answer can differ from what a real call gets.",
		"It leaves out resource control policies, the policies on single resources, such as those of S3 buckets and KMS keys, and the policy that a session was started with.",
		"It was asked about all resources at once, so a policy that names single resources can make it wrong.",
		"It does not know what only a real call has, such as the address of the caller. Where a policy has a condition on that, it can answer that a permission is held although a real call is denied.",
		"It does not say where a service control policy of the organization has a condition, such as one on the Region. Such a policy can deny a permission that is not reported here.",
	}
}

// CheckPermissions asks AWS's policy simulator which permissions of a scan the identity lacks.
func (s *session) CheckPermissions(ctx context.Context, _ plugin.SubAccount) (plugin.PermissionCheck, error) {
	actions := actionsOf(services.Catalog(), quotaCollectors())
	client := iam.NewFromConfig(s.config)
	source, why, err := s.simulated(ctx, client)
	if err != nil {
		return plugin.PermissionCheck{}, err
	}
	if why != "" {
		return unknown(actions, why), nil
	}
	results := map[string]types.EvaluationResult{}
	pages := iam.NewSimulatePrincipalPolicyPaginator(client, &iam.SimulatePrincipalPolicyInput{PolicySourceArn: &source, ActionNames: actions})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err = inSession(err); errors.Is(err, plugin.ErrAccessDenied) {
			slog.WarnContext(ctx, "The permissions are not checked, because AWS refuses the identity the action "+simulateAction, "error", err)
			return unknown(actions, "AWS refuses the identity the action "+simulateAction+", which asks it"), nil
		}
		if err != nil {
			return plugin.PermissionCheck{}, fmt.Errorf("ask AWS's policy simulator: %w", err)
		}
		for _, result := range page.EvaluationResults {
			results[sdk.ToString(result.EvalActionName)] = result
		}
	}
	check := plugin.PermissionCheck{Unknown: map[string]string{}, Limits: limits()}
	for _, action := range actions {
		held, why := decided(results, action)
		switch {
		case why != "":
			check.Unknown[action] = why
		case !held:
			check.Missing = append(check.Missing, action)
		}
	}
	return check, nil
}

// decided says whether the simulator's answer is that an identity has a permission, or why the
// answer is not clear.
func decided(results map[string]types.EvaluationResult, action string) (held bool, why string) {
	result, has := results[action]
	organization := result.OrganizationsDecisionDetail
	switch {
	case !has:
		return false, "AWS's answer does not name it"
	case len(result.MissingContextValues) > 0:
		return false, "a policy has a condition on " + strings.Join(result.MissingContextValues, " and ") + ", which only a real call has"
	case organization != nil && !organization.AllowedByOrganizations:
		// AWS does not say whether such a policy has a condition. Many have one on the Region of the
		// call, and the simulator is not told a Region.
		return false, "a service control policy of the organization denies it, perhaps only under a condition, and AWS does not say which"
	case result.EvalDecision == types.PolicyEvaluationDecisionTypeExplicitDeny:
		// Measured on December 28, 2026: a policy that denies all calls but those from some addresses
		// gives this answer and names no missing value, the same as one that always denies.
		return false, "a policy denies it, perhaps only under a condition, and AWS does not say which"
	default:
		return result.EvalDecision == types.PolicyEvaluationDecisionTypeAllowed, ""
	}
}

// unknown is the check where nothing is known of any permission.
func unknown(actions []string, why string) plugin.PermissionCheck {
	check := plugin.PermissionCheck{Unknown: map[string]string{}}
	for _, action := range actions {
		check.Unknown[action] = why
	}
	return check
}

// simulated returns the ARN of the user or role of the session, as the simulator takes it, or
// why there is none. The sign-in says a role's name without its path, which IAM knows.
func (s *session) simulated(ctx context.Context, client *iam.Client) (source, why string, err error) {
	principal, err := arn.Parse(s.identity.PrincipalId)
	if err != nil {
		return "", "", fmt.Errorf("read the ARN of the identity: %w", err)
	}
	kind, name, _ := strings.Cut(principal.Resource, "/")
	switch {
	case principal.Service == "iam" && kind == "user":
		return s.identity.PrincipalId, "", nil
	case principal.Service != "iam" || kind != "role":
		return "", "AWS's policy simulator takes a user or a role, and the identity is neither", nil
	}
	role, err := client.GetRole(ctx, &iam.GetRoleInput{RoleName: &name})
	if err = inSession(err); errors.Is(err, plugin.ErrAccessDenied) {
		slog.WarnContext(ctx, "The permissions are not checked, because AWS refuses the identity the action iam:GetRole on its own role", "error", err)
		return "", "AWS refuses the identity the action iam:GetRole, which looks up its own role", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("look up the role of the identity: %w", err)
	}
	return sdk.ToString(role.Role.Arn), "", nil
}

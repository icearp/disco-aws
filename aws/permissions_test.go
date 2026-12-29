package aws_test

import (
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/aws"
)

// scanActions returns the actions of the printed policies but for the one of the check itself.
func scanActions(t *testing.T) []string {
	t.Helper()

	var actions []string
	for _, document := range aws.New().Descriptor().Policies {
		actions = append(actions, allowed(t, document)...)
	}
	const own = "iam:SimulatePrincipalPolicy"
	if !slices.Contains(actions, own) {
		t.Errorf("the policies do not allow %s", own)
	}
	return slices.DeleteFunc(actions, func(action string) bool { return action == own })
}

// simulation returns the simulator's answer: each action is allowed, but for those with another
// result.
func simulation(actions []string, others map[string]string) string {
	var results strings.Builder
	for _, action := range actions {
		result, isOther := others[action]
		if !isOther {
			result = "<EvalDecision>allowed</EvalDecision>"
		}
		if result != "" {
			results.WriteString("<member><EvalActionName>" + action + "</EvalActionName>" + result + "</member>")
		}
	}
	return results.String()
}

// page returns one page of the simulator's answer.
func page(results, marker string) answer {
	more := "<IsTruncated>false</IsTruncated>"
	if marker != "" {
		more = "<IsTruncated>true</IsTruncated><Marker>" + marker + "</Marker>"
	}
	return answer{http.StatusOK, `<SimulatePrincipalPolicyResponse><SimulatePrincipalPolicyResult><EvaluationResults>` + results + `</EvaluationResults>` + more + `</SimulatePrincipalPolicyResult></SimulatePrincipalPolicyResponse>`}
}

// check asks for the permissions of an identity.
func check(t *testing.T, c *cloud) (plugin.PermissionCheck, error) {
	t.Helper()

	session, err := open(t, c, nil)
	if err != nil {
		t.Fatalf("open the session: %v", err)
	}
	return session.CheckPermissions(t.Context(), plugin.SubAccount{SubAccountId: accountId})
}

// TestCheckPermissions covers "Permissions are inspectable" in the design: what the simulator
// denies is missing, and what it cannot say for sure is unknown and not held.
func TestCheckPermissions(t *testing.T) {
	t.Parallel()

	actions := scanActions(t)
	const (
		denied, forbidden, bounded = "ec2:DescribeVpcs", "s3:GetBucketPolicy", "kms:ListKeys"
		conditional, denyIf        = "ec2:DescribeSubnets", "ec2:DescribeInstances"
		organization, unnamed      = "ec2:DescribeVolumes", "iam:ListUsers"
	)
	const condition = "<MissingContextValues><member>aws:SourceIp</member></MissingContextValues>"
	others := map[string]string{
		denied:       "<EvalDecision>implicitDeny</EvalDecision>",
		forbidden:    "<EvalDecision>explicitDeny</EvalDecision>",
		bounded:      "<EvalDecision>implicitDeny</EvalDecision><PermissionsBoundaryDecisionDetail><AllowedByPermissionsBoundary>false</AllowedByPermissionsBoundary></PermissionsBoundaryDecisionDetail>",
		conditional:  "<EvalDecision>allowed</EvalDecision>" + condition,
		denyIf:       "<EvalDecision>explicitDeny</EvalDecision>" + condition,
		organization: "<EvalDecision>explicitDeny</EvalDecision><OrganizationsDecisionDetail><AllowedByOrganizations>false</AllowedByOrganizations></OrganizationsDecisionDetail>",
		unnamed:      "",
	}
	half := len(actions) / 2
	c := &cloud{answers: map[string]answer{
		"GetCallerIdentity":                   caller(user),
		"SimulatePrincipalPolicy":             page(simulation(actions[:half], others), "more"),
		"SimulatePrincipalPolicy Marker=more": page(simulation(actions[half:], others), ""),
	}}
	got, err := check(t, c)
	if err != nil {
		t.Fatalf("CheckPermissions gave the error %v", err)
	}
	if want := slices.Sorted(slices.Values([]string{denied, bounded})); !slices.Equal(slices.Sorted(slices.Values(got.Missing)), want) {
		t.Errorf("missing are %q, want %q", got.Missing, want)
	}
	if want := slices.Sorted(slices.Values([]string{forbidden, conditional, denyIf, organization, unnamed})); !slices.Equal(slices.Sorted(maps.Keys(got.Unknown)), want) {
		t.Errorf("unknown are %q, want %q", got.Unknown, want)
	}
	if !strings.Contains(got.Unknown[conditional], "aws:SourceIp") || len(got.Limits) == 0 {
		t.Errorf("the reason is %q and the limits %q, want the condition's key and some limits", got.Unknown[conditional], got.Limits)
	}
	if asked := askedAbout(t, c.sent[1]); !slices.Equal(asked, slices.Sorted(slices.Values(actions))) {
		t.Errorf("the simulator was asked about %q, want %q", asked, actions)
	}
}

// askedAbout returns the actions that the body of a request to the simulator names, in order.
func askedAbout(t *testing.T, body string) []string {
	t.Helper()

	values, err := url.ParseQuery(body)
	if err != nil {
		t.Fatalf("read the request %q: %v", body, err)
	}
	var actions []string
	for name, value := range values {
		if strings.HasPrefix(name, "ActionNames.member.") {
			actions = append(actions, value...)
		}
	}
	slices.Sort(actions)
	return actions
}

// TestCheckPermissionsOfARole covers a role with a path: the sign-in names the role without it,
// and the simulator does not know the role by that name.
func TestCheckPermissionsOfARole(t *testing.T) {
	t.Parallel()

	c := &cloud{answers: map[string]answer{
		"GetCallerIdentity":        caller("arn:aws:sts::" + accountId + ":assumed-role/auditor/session"),
		"GetRole RoleName=auditor": {http.StatusOK, `<GetRoleResponse><GetRoleResult><Role><Arn>arn:aws:iam::` + accountId + `:role/deep/path/auditor</Arn></Role></GetRoleResult></GetRoleResponse>`},
		"SimulatePrincipalPolicy PolicySourceArn=arn%3Aaws%3Aiam%3A%3A" + accountId + "%3Arole%2Fdeep%2Fpath%2Fauditor": page(simulation(scanActions(t), nil), ""),
	}}
	if got, err := check(t, c); err != nil || len(got.Missing) > 0 || len(got.Unknown) > 0 {
		t.Errorf("CheckPermissions gave %+v and the error %v, want nothing missing and nothing unknown", got, err)
	}
}

// TestCheckPermissionsThatCannotBeAsked covers what AWS cannot answer: every permission is
// unknown then, and none reads as held.
func TestCheckPermissionsThatCannotBeAsked(t *testing.T) {
	t.Parallel()

	role, denied := caller("arn:aws:sts::"+accountId+":assumed-role/auditor/session"), refusal(http.StatusForbidden, "AccessDenied")
	for name, test := range map[string]struct {
		answers map[string]answer
		reason  string
	}{
		"the root user":        {map[string]answer{"GetCallerIdentity": caller("arn:aws:iam::" + accountId + ":root")}, "neither"},
		"a federated user":     {map[string]answer{"GetCallerIdentity": caller("arn:aws:sts::" + accountId + ":federated-user/someone")}, "neither"},
		"no right to ask":      {map[string]answer{"GetCallerIdentity": caller(user), "SimulatePrincipalPolicy": denied}, "iam:SimulatePrincipalPolicy"},
		"no right to the role": {map[string]answer{"GetCallerIdentity": role, "GetRole": denied}, "iam:GetRole"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := check(t, &cloud{answers: test.answers})
			if err != nil || len(got.Missing) > 0 {
				t.Fatalf("CheckPermissions gave %+v and the error %v", got, err)
			}
			for _, action := range scanActions(t) {
				if !strings.Contains(got.Unknown[action], test.reason) {
					t.Fatalf("the reason for %s is %q, want one with %q", action, got.Unknown[action], test.reason)
				}
			}
		})
	}
}

// TestCheckPermissionsThatFails covers a fault of AWS: it is an error, and no answer.
func TestCheckPermissionsThatFails(t *testing.T) {
	t.Parallel()

	fault := refusal(http.StatusInternalServerError, "ServiceFailure")
	for name, answers := range map[string]map[string]answer{
		"the simulator": {"GetCallerIdentity": caller(user), "SimulatePrincipalPolicy": fault},
		"the role":      {"GetCallerIdentity": caller("arn:aws:sts::" + accountId + ":assumed-role/auditor/session"), "GetRole": fault},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got, err := check(t, &cloud{answers: answers}); !errors.Is(err, plugin.ErrUnavailable) {
				t.Errorf("CheckPermissions gave %+v and the error %v, want ErrUnavailable", got, err)
			}
		})
	}
}

package aws_test

import (
	"bufio"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/aws"
	"github.com/icearp/disco-aws/internal/engine"
	"github.com/icearp/disco-aws/internal/plan"
	"github.com/icearp/disco-aws/internal/services"
)

// The tests of this file run the provider against made-up answers. The client that sends the
// requests is the one thing of the SDK that is not the real one, so nothing leaves the
// computer, and no credentials of it are read.

const accountId = "123456789012"

// answer is what the made-up AWS says to one operation.
type answer struct {
	status int
	body   string
}

// cloud answers requests by the operation, and notes where they went.
type cloud struct {
	// answers are by the operation. One for the requests that have an input is by the operation,
	// a space and that input as the request has it.
	answers map[string]answer

	// refusal is what asking for credentials gives, once the operation refuseAfter was asked for
	// or, without one, from the start.
	refusal     error
	refuseAfter string

	mutex sync.Mutex
	asked []string
	sent  []string // the body of each request
}

// Do answers a request.
func (c *cloud) Do(request *http.Request) (*http.Response, error) {
	var body []byte
	if request.Body != nil {
		var err error
		if body, err = io.ReadAll(request.Body); err != nil {
			return nil, fmt.Errorf("read the request: %w", err)
		}
	}
	name := strings.TrimPrefix(request.URL.Path, "/")
	if form, err := url.ParseQuery(string(body)); err == nil && form.Has("Action") {
		name = form.Get("Action")
	}
	c.mutex.Lock()
	c.asked = append(c.asked, name+" "+request.URL.Host)
	c.sent = append(c.sent, string(body))
	c.mutex.Unlock()
	given, has := c.answers[name]
	for asked, other := range c.answers {
		operation, input, isNarrow := strings.Cut(asked, " ")
		if isNarrow && operation == name && strings.Contains(string(body), input) {
			given, has = other, true
		}
	}
	if !has {
		return nil, errors.New("the made-up network has no way to " + name)
	}
	return &http.Response{StatusCode: given.status, Header: http.Header{"Content-Type": {"text/xml"}}, Body: io.NopCloser(strings.NewReader(given.body)), Request: request}, nil
}

// Retrieve gives made-up credentials, or the refusal.
func (c *cloud) Retrieve(context.Context) (sdk.Credentials, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()

	due := c.refuseAfter == "" || slices.ContainsFunc(c.asked, func(one string) bool { return strings.HasPrefix(one, c.refuseAfter+" ") })
	if c.refusal != nil && due {
		return sdk.Credentials{}, c.refusal
	}
	return sdk.Credentials{AccessKeyID: "made-up", SecretAccessKey: "made-up"}, nil
}

// caller returns the answer that says who the credentials belong to.
func caller(arn string) answer {
	return answer{http.StatusOK, `<GetCallerIdentityResponse><GetCallerIdentityResult><Arn>` + arn + `</Arn><Account>` + accountId + `</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`}
}

// refusal returns an error answer in the form of the services that speak XML.
func refusal(status int, code string) answer {
	return answer{status, `<ErrorResponse><Error><Type>Sender</Type><Code>` + code + `</Code><Message>made up</Message></Error></ErrorResponse>`}
}

const user = "arn:aws:iam::" + accountId + ":user/auditor"

// open signs in to a made-up AWS.
func open(t *testing.T, c *cloud, opts map[string]string) (plugin.Session, error) {
	t.Helper()

	provider := aws.NewWith(func(_ context.Context, profile string) (sdk.Config, error) {
		if profile == "none" {
			return sdk.Config{}, errors.New("there is no such profile")
		}
		return sdk.Config{
			HTTPClient: c, RetryMaxAttempts: 1, Credentials: c, Region: "us-east-1",
		}, nil
	})
	return provider.Open(t.Context(), opts)
}

// TestDescriptor covers "Descriptor" in the provider contract of the design.
func TestDescriptor(t *testing.T) {
	t.Parallel()

	got := aws.New().Descriptor()
	if got.Key != "aws" || got.ServiceProviderName != "AWS" || got.ContractVersion != "0.1" || !slices.Equal(got.Transports, []string{"jsonl"}) {
		t.Errorf("the descriptor is %q of %q, contract %q over %q, want aws of AWS, 0.1 and jsonl", got.Key, got.ServiceProviderName, got.ContractVersion, got.Transports)
	}
	if len(got.Options) != 1 || got.Options[0].Name != "profile" || !got.Options[0].Identity || got.Options[0].Help == "" {
		t.Errorf("the options are %+v, want profile, which selects the identity", got.Options)
	}
	if len(got.Collectors) == 0 || len(got.Policies) == 0 {
		t.Errorf("there are %d collectors and %d policies, want some of each", len(got.Collectors), len(got.Policies))
	}
}

// TestCoverage covers "Two parts for coverage and doctor" in the design: AWS's list of resource
// types is there, and each type of a service that is scanned is in the catalog, is in a type of
// the catalog, or has a reason.
func TestCoverage(t *testing.T) {
	t.Parallel()

	descriptor := aws.New().Descriptor()
	got := descriptor.Coverage
	if got == nil || got.List == "" || len(got.Types) == 0 || got.Hints == 0 {
		t.Fatalf("the coverage is %+v, want a list with its types, and hints", got)
	}
	inCatalog, scanned := map[string]bool{}, map[string]bool{}
	for _, collector := range descriptor.Collectors {
		for _, name := range collector.ResourceTypes {
			inCatalog[name] = true
			scanned[name[:strings.LastIndex(name, ":")]] = true
		}
	}
	for _, name := range got.Types {
		if scanned[name[:strings.LastIndex(name, ":")]] && !inCatalog[name] && got.FoundIn[name] == "" && got.Gaps[name] == "" {
			t.Errorf("nothing says why %s is not in the catalog", name)
		}
	}
	for name, in := range got.FoundIn {
		if !inCatalog[in] || !slices.Contains(got.Types, name) {
			t.Errorf("%s is said to be in %s, want a type of the list in one of the catalog", name, in)
		}
	}
}

// allowed returns the actions of a policy document, and fails the test for one that is not in
// the form of IAM or is too long.
func allowed(t *testing.T, document string) []string {
	t.Helper()

	var policy struct {
		Version   string `json:"Version"`
		Statement []struct {
			Effect   string   `json:"Effect"`
			Resource string   `json:"Resource"`
			Action   []string `json:"Action"`
		} `json:"Statement"`
	}
	if err := json.Unmarshal([]byte(document), &policy, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("the policy is no document of IAM: %v", err)
	}
	if policy.Version != "2012-10-17" || len(policy.Statement) != 1 || policy.Statement[0].Effect != "Allow" || policy.Statement[0].Resource != "*" {
		t.Fatalf("the policy is %+v, want one statement that allows actions on every resource", policy)
	}
	if size := len(strings.Join(strings.Fields(document), "")); size > aws.MaxPolicy {
		t.Errorf("a policy has %d characters without white space, and IAM takes %d", size, aws.MaxPolicy)
	}
	return policy.Statement[0].Action
}

// TestPolicies covers "Permissions are inspectable" in the design: the policies allow every
// action of the catalog and of a session, and each is within IAM's limit.
func TestPolicies(t *testing.T) {
	t.Parallel()

	descriptor := aws.New().Descriptor()
	var actions []string
	for _, document := range descriptor.Policies {
		actions = append(actions, allowed(t, document)...)
	}
	// The last is for the check of the permissions, which no scan makes.
	want := []string{"account:GetAccountInformation", "account:ListRegions", "iam:SimulatePrincipalPolicy"}
	for _, collector := range descriptor.Collectors {
		want = append(want, collector.Permissions...)
	}
	slices.Sort(want)
	if want = slices.Compact(want); !slices.Equal(actions, want) {
		t.Errorf("the policies allow %q, want %q", actions, want)
	}

	var many []string
	for i := range 700 {
		many = append(many, fmt.Sprintf("zoo:DescribeCage%03d", i))
	}
	documents := aws.Policies(many)
	var got []string
	for _, document := range documents {
		got = append(got, allowed(t, document)...)
	}
	// 6,144 characters hold 263 actions of 22 characters with their quotes and comma.
	if !slices.Equal(got, many) || len(documents) != 3 {
		t.Errorf("%d policies allow %d actions, want 3 and the 700 in order", len(documents), len(got))
	}
	if got := aws.Policies(nil); got != nil {
		t.Errorf("no action gives the policies %q, want none", got)
	}
}

// TestOpen covers "Identity" in the provider contract of the design.
func TestOpen(t *testing.T) {
	t.Parallel()

	for arn, want := range map[string]string{
		user:                                  user,
		"arn:aws:iam::" + accountId + ":root": "arn:aws:iam::" + accountId + ":root",
		"arn:aws:sts::" + accountId + ":assumed-role/audit/me@example.com": "arn:aws:iam::" + accountId + ":role/audit",
		"arn:aws-cn:sts::" + accountId + ":assumed-role/audit/me":          "arn:aws-cn:iam::" + accountId + ":role/audit",
		"arn:aws:sts::" + accountId + ":federated-user/me":                 "arn:aws:sts::" + accountId + ":federated-user/me",
	} {
		session, err := open(t, &cloud{answers: map[string]answer{"GetCallerIdentity": caller(arn)}}, map[string]string{"profile": "audit"})
		if err != nil {
			t.Fatalf("Open gave the error %v", err)
		}
		if got := session.Identity(); got.PrincipalId != want || got.SubAccountId != accountId {
			t.Errorf("%s: the identity is %+v, want %s in %s", arn, got, want, accountId)
		}
		if err := session.Close(); err != nil {
			t.Errorf("Close gave the error %v", err)
		}
	}
}

// TestOpenThatFails covers the errors of the same: each has the code of the contract that says
// what to do.
func TestOpenThatFails(t *testing.T) {
	t.Parallel()

	for name, one := range map[string]struct {
		opts   map[string]string
		answer answer
		want   string
	}{
		"AnExpiredToken":     {answer: refusal(http.StatusForbidden, "ExpiredToken"), want: "CredentialsExpired"},
		"AFaultOfAWS":        {answer: refusal(http.StatusServiceUnavailable, "ServiceUnavailable"), want: "Unavailable"},
		"AWrongKey":          {answer: refusal(http.StatusForbidden, "InvalidClientTokenId"), want: "Internal"},
		"AnAnswerWithNoArn":  {answer: caller(""), want: "Internal"},
		"AnUnknownOption":    {opts: map[string]string{"tenant-id": "x"}, answer: caller(user), want: "Internal"},
		"AProfileThatIsNone": {opts: map[string]string{"profile": "none"}, answer: caller(user), want: "Internal"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			session, err := open(t, &cloud{answers: map[string]answer{"GetCallerIdentity": one.answer}}, one.opts)
			if session != nil || plugin.ErrorCode(err) != one.want {
				t.Errorf("Open gave the session %v and the error %v, want none and the code %s", session, err, one.want)
			}
		})
	}
	if _, err := open(t, &cloud{}, nil); plugin.ErrorCode(err) != "Unavailable" {
		t.Errorf("with no network Open gave the error %v, want the code Unavailable", err)
	}
	if _, err := open(t, &cloud{}, map[string]string{"region": "x"}); !errors.Is(err, aws.ErrOption) {
		t.Errorf("an unknown option gave the error %v, want ErrOption", err)
	}
}

// TestPlaces covers what a session says of the account and its Regions.
func TestPlaces(t *testing.T) {
	t.Parallel()

	c := &cloud{answers: map[string]answer{
		"GetCallerIdentity": caller(user), "getAccountInformation": {http.StatusOK, `{"AccountName": "zoo"}`},
		"listRegions": {http.StatusOK, `{"Regions": [{"RegionName": "eu-west-1"}, {"RegionName": "us-east-1"}]}`},
	}}
	session, err := open(t, c, nil)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	partitions, err := session.Partitions(t.Context())
	if err != nil || !slices.Equal(partitions, []plugin.Partition{{PartitionId: "aws"}}) {
		t.Fatalf("Partitions gave %+v and the error %v, want aws", partitions, err)
	}
	zoo := plugin.SubAccount{SubAccountId: accountId, SubAccountName: "zoo", PartitionId: "aws"}
	if got, problem := session.SubAccounts(t.Context(), partitions[0]); problem != nil || !slices.Equal(got, []plugin.SubAccount{zoo}) {
		t.Errorf("SubAccounts gave %+v and the error %v, want %+v", got, problem, zoo)
	}
	regions, err := session.Regions(t.Context(), zoo)
	if err != nil || len(regions) != 2 || regions[0].RegionId != "eu-west-1" || regions[1].RegionId != "us-east-1" {
		t.Errorf("Regions gave %+v and the error %v, want eu-west-1 and us-east-1", regions, err)
	}
	if got, want := c.sent[len(c.sent)-1], `{"RegionOptStatusContains":["ENABLED","ENABLED_BY_DEFAULT"]}`; got != want {
		t.Errorf("Regions asked for %s, want %s", got, want)
	}

	denied := answer{http.StatusForbidden, `{"__type": "AccessDeniedException", "message": "made up"}`}
	c.answers["getAccountInformation"], c.answers["listRegions"] = denied, denied
	zoo.SubAccountName = ""
	if got, problem := session.SubAccounts(t.Context(), partitions[0]); problem != nil || !slices.Equal(got, []plugin.SubAccount{zoo}) {
		t.Errorf("with the name denied SubAccounts gave %+v and the error %v, want %+v", got, problem, zoo)
	}
	if got, problem := session.Regions(t.Context(), zoo); !errors.Is(problem, plugin.ErrAccessDenied) || got != nil {
		t.Errorf("with the list denied Regions gave %+v and the error %v, want plugin.ErrAccessDenied", got, problem)
	}
	c.answers["getAccountInformation"] = answer{http.StatusInternalServerError, `{}`}
	if got, problem := session.SubAccounts(t.Context(), partitions[0]); !errors.Is(problem, plugin.ErrUnavailable) || got != nil {
		t.Errorf("with a fault of AWS SubAccounts gave %+v and the error %v, want plugin.ErrUnavailable", got, problem)
	}

	// A session that may not renew its credentials has ended, and is not one with no permission.
	c.refusal = &smithy.GenericAPIError{Code: "AccessDenied", Message: "made up"}
	if got, problem := session.SubAccounts(t.Context(), partitions[0]); !errors.Is(problem, plugin.ErrCredentialsExpired) || got != nil {
		t.Errorf("with a refused sign-in SubAccounts gave %+v and the error %v, want plugin.ErrCredentialsExpired", got, problem)
	}
	if got, problem := session.Regions(t.Context(), zoo); !errors.Is(problem, plugin.ErrCredentialsExpired) || got != nil {
		t.Errorf("with a refused sign-in Regions gave %+v and the error %v, want plugin.ErrCredentialsExpired", got, problem)
	}
}

const groups = `<ListGroupsResponse><ListGroupsResult><Groups><member><Path>/</Path><GroupName>keepers</GroupName><GroupId>G1</GroupId>` +
	`<Arn>arn:aws:iam::` + accountId + `:group/keepers</Arn><CreateDate>2026-12-03T00:00:00Z</CreateDate></member></Groups><IsTruncated>false</IsTruncated></ListGroupsResult></ListGroupsResponse>`

// TestCollect covers one unit from the request to the record, with the real plan and the real
// stubs of IAM's groups.
func TestCollect(t *testing.T) {
	t.Parallel()

	c := &cloud{answers: map[string]answer{
		"GetCallerIdentity": caller(user), "ListGroups": {http.StatusOK, groups},
		"GetGroup":                  refusal(http.StatusNotFound, "NoSuchEntity"),
		"ListAttachedGroupPolicies": refusal(http.StatusForbidden, "AccessDenied"),
		"ListGroupPolicies":         {http.StatusOK, `<ListGroupPoliciesResponse><ListGroupPoliciesResult><PolicyNames><member>feed</member></PolicyNames></ListGroupPoliciesResult></ListGroupPoliciesResponse>`},
		"GetGroupPolicy":            {http.StatusOK, `<GetGroupPolicyResponse><GetGroupPolicyResult><PolicyName>feed</PolicyName><PolicyDocument>%7B%22Statement%22%3A%5B%5D%7D</PolicyDocument></GetGroupPolicyResult></GetGroupPolicyResponse>`},
	}}
	session, err := open(t, c, nil)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	unit := plugin.Unit{CollectorId: "aws.iam.group", PartitionId: "aws", SubAccountId: accountId}
	collect := func() ([]plugin.Record, error) {
		var records []plugin.Record
		for record, err := range session.Collect(t.Context(), unit) {
			if err != nil {
				return records, err
			}
			records = append(records, record)
		}
		return records, nil
	}
	records, err := collect()
	if err != nil || len(records) != 2 {
		t.Fatalf("Collect gave %d records and the error %v, want a group and the complete claim", len(records), err)
	}
	group, is := records[0].(plugin.Resource)
	if !is {
		t.Fatalf("the first record is a %T, want a resource", records[0])
	}
	// GetGroup is asked last, and no read is answered after it, so the group can be gone.
	unread := []plugin.Unread{{Operation: "ListAttachedGroupPolicies", Code: "AccessDenied"}, {Operation: "GetGroup", Code: "NotFound"}}
	if group.ResourceName != "keepers" || group.UniqueId != "G1" || group.SubAccountId != accountId || !slices.Equal(group.Unread, unread) {
		t.Errorf("the group is %+v, want keepers with the ID G1, unread %+v", group, unread)
	}
	if want := `"GetGroupPolicy":[{"PolicyDocument":{"Statement":[]},"PolicyName":"feed"}]`; !strings.Contains(string(group.Properties), want) {
		t.Errorf("the properties are %s, want %s in them", group.Properties, want)
	}
	if !slices.Contains(c.asked, "ListGroups iam.amazonaws.com") {
		t.Errorf("the requests are %q, want one to IAM's endpoint", c.asked)
	}

	c.answers["ListGroups"] = refusal(http.StatusForbidden, "AccessDenied")
	if records, err := collect(); !errors.Is(err, plugin.ErrAccessDenied) || len(records) != 0 {
		t.Errorf("a denied list gave %d records and the error %v, want none and plugin.ErrAccessDenied", len(records), err)
	}
	unit.CollectorId = "aws.zoo.cage"
	if records, err := collect(); err == nil || len(records) != 0 {
		t.Errorf("an unknown collector gave %d records and the error %v, want none and an error", len(records), err)
	}
}

// proxies is an answer of RDS with a proxy, and targets one with its target group.
const (
	proxies = `<DescribeDBProxiesResponse><DescribeDBProxiesResult><DBProxies>` +
		`<member><DBProxyName>leo</DBProxyName><DBProxyArn>arn:aws:rds:us-east-1:` + accountId + `:db-proxy:prx-1</DBProxyArn></member>` +
		`</DBProxies></DescribeDBProxiesResult></DescribeDBProxiesResponse>`
	targets = `<DescribeDBProxyTargetGroupsResponse><DescribeDBProxyTargetGroupsResult><TargetGroups>` +
		`<member><DBProxyName>leo</DBProxyName><TargetGroupName>default</TargetGroupName><TargetGroupArn>arn:aws:rds:us-east-1:` + accountId + `:target-group:prx-tg-1</TargetGroupArn></member>` +
		`</TargetGroups></DescribeDBProxyTargetGroupsResult></DescribeDBProxyTargetGroupsResponse>`
)

// TestCollectChildren covers "Children" among the engine's rules in part 3 of the same part of the
// design: a child is listed under what the unit of its parent listed, in the same scope. The unit
// of the child does not claim to be whole where that of the parent did not, or did not run.
func TestCollectChildren(t *testing.T) {
	t.Parallel()

	c := &cloud{answers: map[string]answer{
		"GetCallerIdentity": caller(user), "DescribeDBProxies": {http.StatusOK, proxies}, "DescribeDBProxyTargetGroups": {http.StatusOK, targets},
		"ListTagsForResource": refusal(http.StatusForbidden, "AccessDenied"), "DescribeDBProxyTargets": refusal(http.StatusForbidden, "AccessDenied"),
	}}
	session, err := open(t, c, nil)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	collect := func(collector, region string) (parents []string, whole bool) {
		for record, err := range session.Collect(t.Context(), plugin.Unit{CollectorId: collector, PartitionId: "aws", SubAccountId: accountId, RegionId: region}) {
			switch one := record.(type) {
			case plugin.Resource:
				parents = append(parents, one.ParentResourceId)
			case plugin.Complete:
				whole = true
			default:
				t.Logf("%s in %s ended with the error %v", collector, region, err)
			}
		}
		return parents, whole
	}
	child := func(what, region string, want []string, wantWhole bool) {
		t.Helper()
		if got, whole := collect("aws.rds.dbproxytargetgroup", region); !slices.Equal(got, want) || whole != wantWhole {
			t.Errorf("%s: the target groups are under %q, whole %t, want %q and %t", what, got, whole, want, wantWhole)
		}
	}
	proxy := []string{"arn:aws:rds:us-east-1:" + accountId + ":db-proxy:prx-1"}

	child("before the proxies", "us-east-1", nil, false)
	collect("aws.rds.dbproxy", "us-east-1")
	child("after the proxies", "us-east-1", proxy, true)
	if !slices.ContainsFunc(c.sent, func(body string) bool {
		return strings.Contains(body, "Action=DescribeDBProxyTargetGroups") && strings.Contains(body, "DBProxyName=leo")
	}) {
		t.Errorf("the requests are %q, want the target groups of the proxy leo", c.sent)
	}
	child("in another Region", "us-west-2", nil, false)
	c.answers["DescribeDBProxies"] = refusal(http.StatusForbidden, "AccessDenied")
	collect("aws.rds.dbproxy", "us-east-1")
	child("after a second run that was refused", "us-east-1", nil, false)
}

// TestCollectWhatAnotherNames covers "Reading by ID what another record names" in the design:
// the unit of the snapshots asks for the one that a volume names, and the record has the name
// that the list of known accounts gives its owner.
func TestCollectWhatAnotherNames(t *testing.T) {
	t.Parallel()

	known := map[string]plan.Account{}
	if err := json.Unmarshal(services.Accounts(), &known); err != nil {
		t.Fatal(err)
	}
	var vendor string
	for id, one := range known {
		if !one.IsProvider {
			vendor = id
		}
	}
	c := &cloud{answers: map[string]answer{
		"GetCallerIdentity": caller(user), "DescribeVolumeAttribute": refusal(http.StatusForbidden, "AccessDenied"),
		"DescribeVolumes": {http.StatusOK, `<DescribeVolumesResponse><volumeSet><item><volumeId>vol-1</volumeId><snapshotId>snap-1</snapshotId>` +
			`<volumeArn>arn:aws:ec2:us-east-1:` + accountId + `:volume/vol-1</volumeArn></item></volumeSet></DescribeVolumesResponse>`},
		"DescribeSnapshots Owner.1=self": {http.StatusOK, `<DescribeSnapshotsResponse><snapshotSet></snapshotSet></DescribeSnapshotsResponse>`},
		"DescribeSnapshots SnapshotId.1=snap-1": {http.StatusOK, `<DescribeSnapshotsResponse><snapshotSet><item><snapshotId>snap-1</snapshotId><ownerId>` + vendor +
			`</ownerId></item></snapshotSet></DescribeSnapshotsResponse>`},
	}}
	session, err := open(t, c, nil)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	var snapshots []plugin.Resource
	for _, collector := range []string{"aws.ec2.volume", "aws.ec2.snapshot"} {
		for record, err := range session.Collect(t.Context(), plugin.Unit{CollectorId: collector, PartitionId: "aws", SubAccountId: accountId, RegionId: "us-east-1"}) {
			if err != nil {
				t.Fatalf("%s gave the error %v", collector, err)
			}
			if one, is := record.(plugin.Resource); is && one.ResourceType == "AWS::EC2::Snapshot" {
				snapshots = append(snapshots, one)
			}
		}
	}
	if len(snapshots) != 1 || snapshots[0].OwnerAccountName != known[vendor].Name {
		t.Errorf("the snapshots are %+v, want the one that the volume names, whose owner has the name %q", snapshots, known[vendor].Name)
	}
}

// TestCallRegion covers a global type that the endpoint of one Region answers for: neither the
// scan unit nor the identity names that Region.
func TestCallRegion(t *testing.T) {
	t.Parallel()

	c := &cloud{answers: map[string]answer{"GetCallerIdentity": caller(user)}}
	session, err := open(t, c, nil)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	unit := plugin.Unit{CollectorId: "aws.s3control.multiregionaccesspoint", PartitionId: "aws", SubAccountId: accountId}
	for record, err := range session.Collect(t.Context(), unit) {
		if !errors.Is(err, plugin.ErrUnavailable) {
			t.Errorf("Collect gave %+v and the error %v, want that of the network", record, err)
		}
	}
	if !slices.ContainsFunc(c.asked, func(one string) bool {
		return strings.HasSuffix(one, " "+accountId+".s3-control.us-west-2.amazonaws.com")
	}) {
		t.Errorf("the requests are %q, want one to S3 Control's endpoint of the account in us-west-2", c.asked)
	}
}

// TestEveryCollectorHasAPlan runs each collector of the catalog once. A list call that fails
// proves that the plan was found and its stub was called.
func TestEveryCollectorHasAPlan(t *testing.T) {
	t.Parallel()

	session, err := open(t, &cloud{answers: map[string]answer{"GetCallerIdentity": caller(user)}}, nil)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	for _, collector := range aws.New().Descriptor().Collectors {
		if len(collector.Parents) > 0 || len(collector.ResourceTypes) == 0 {
			continue // It makes no call without a parent, or it is of quotas. Both have tests of their own.
		}
		for record, err := range session.Collect(t.Context(), plugin.Unit{CollectorId: collector.CollectorId, SubAccountId: accountId, RegionId: "us-west-2"}) {
			if !errors.Is(err, plugin.ErrUnavailable) || !strings.Contains(err.Error(), collector.ResourceTypes[0]) {
				t.Errorf("%s gave %+v and the error %v, want the error of its list call", collector.CollectorId, record, err)
			}
		}
	}
}

// TestClassify covers "Errors" in part 3 of "Provider plugin code structure" in the design.
func TestClassify(t *testing.T) {
	t.Parallel()

	coded := func(code string) error {
		return fmt.Errorf("call AWS: %w", &smithy.GenericAPIError{Code: code, Message: "made up"})
	}
	answered := func(status int, code string) error {
		return &awshttp.ResponseError{ResponseError: &smithyhttp.ResponseError{
			Response: &smithyhttp.Response{Response: &http.Response{StatusCode: status}}, Err: coded(code),
		}}
	}
	for _, one := range []struct {
		err     error
		outcome engine.Outcome
		code    string
	}{
		{coded("AccessDenied"), engine.Denied, "AccessDenied"},
		{coded("AccessDeniedException"), engine.Denied, "AccessDenied"},
		{coded("NoSuchEntity"), engine.Gone, "Internal"},
		{coded("NotFoundException"), engine.Gone, "Internal"},
		{coded("InvalidVolume.NotFound"), engine.Gone, "Internal"},
		{coded("UnsupportedOperationException"), engine.NotConfigured, "Unsupported"},
		{coded("UnsupportedOperation"), engine.NotConfigured, "Unsupported"},
		{coded("InvalidAction"), engine.NotConfigured, "Unsupported"},
		{coded("NoSuchBucket"), engine.Gone, "Internal"},
		{answered(http.StatusMethodNotAllowed, "V1APIsNotAllowed"), engine.NotConfigured, "Internal"},
		{answered(http.StatusMethodNotAllowed, "MethodNotAllowed"), engine.Fatal, "Internal"},
		{answered(http.StatusForbidden, "UnknownError"), engine.Denied, "AccessDenied"},
		{answered(http.StatusForbidden, "SignatureDoesNotMatch"), engine.Fatal, "Internal"},
		{answered(http.StatusBadRequest, "UnknownError"), engine.Fatal, "Internal"},
		{coded("UnsupportedMediaTypeException"), engine.Fatal, "Internal"},
		{answered(http.StatusServiceUnavailable, "NotFoundException"), engine.Fatal, "Unavailable"},
		{coded("ExpiredToken"), engine.Fatal, "CredentialsExpired"},
		{coded("ExpiredTokenException"), engine.Fatal, "CredentialsExpired"},
		{coded("Throttling"), engine.Fatal, "Throttled"},
		{coded("ValidationError"), engine.Fatal, "Internal"},
		{&smithy.CanceledError{Err: context.Canceled}, engine.Fatal, "Canceled"},
		{engine.ErrPlan, engine.Fatal, "Internal"},
	} {
		outcome, err := aws.Classify("GetCage", one.err)
		if outcome != one.outcome || plugin.ErrorCode(err) != one.code || !errors.Is(err, one.err) {
			t.Errorf("%v is the outcome %d and the error %v, want %d and the code %s", one.err, outcome, err, one.outcome, one.code)
		}
	}
}

// TestSignInOfThisComputer covers "Credentials stay native" and "Expired credentials" in the
// design: the SDK reads its real configuration, here from files of the test's own. It runs in a
// process of its own, because the SDK reads the environment.
func TestSignInOfThisComputer(t *testing.T) {
	t.Parallel()

	if os.Getenv("DISCO_AWS_TEST_OPEN") == "1" {
		_, err := aws.New().Open(t.Context(), map[string]string{"profile": "audit"})
		t.Fatalf("Open gave the code %s and the error %v", plugin.ErrorCode(err), err)
	}
	for name, one := range map[string]struct{ config, code, says string }{
		"NoSuchProfile": {code: "Internal", says: "audit"},
		"NoSavedSSOSession": {code: "CredentialsExpired", config: "[profile audit]\nsso_session = zoo\nsso_account_id = " + accountId + "\nsso_role_name = audit\nregion = us-east-1\n" +
			"[sso-session zoo]\nsso_region = us-east-1\nsso_start_url = https://zoo.example.com/start\n"},
		"NoSavedSSOSignIn": {code: "CredentialsExpired", config: "[profile audit]\nsso_region = us-east-1\nsso_start_url = https://zoo.example.com/start\nsso_account_id = " + accountId + "\nsso_role_name = audit\nregion = us-east-1\n"},
		"NoSavedLogin":     {code: "CredentialsExpired", config: "[profile audit]\nlogin_session = " + user + "\nregion = us-east-1\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			home := t.TempDir()
			if err := os.WriteFile(home+"/config", []byte(one.config), 0o600); err != nil {
				t.Fatalf("write the configuration: %v", err)
			}
			command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSignInOfThisComputer$") //nolint:gosec // the test's own program
			command.Env = []string{"DISCO_AWS_TEST_OPEN=1", "AWS_CONFIG_FILE=" + home + "/config", "AWS_SHARED_CREDENTIALS_FILE=" + home + "/credentials", "HOME=" + home}
			out, err := command.CombinedOutput()
			if err == nil || !strings.Contains(string(out), "the code "+one.code+" ") || !strings.Contains(string(out), one.says) {
				t.Errorf("Open gave %v and said:\n%s\nwant the code %s", err, out, one.code)
			}
		})
	}
}

// TestCredentialsThatEnd covers "Expired credentials" in the design: a session whose
// credentials cannot be renewed in the middle of a unit ends the unit, and is not taken for a
// call that the identity may not make.
func TestCredentialsThatEnd(t *testing.T) {
	t.Parallel()

	for code, want := range map[string]string{
		"AccessDenied": "CredentialsExpired", "ForbiddenException": "CredentialsExpired", "NoSuchEntity": "CredentialsExpired",
		"UnauthorizedException": "CredentialsExpired", "Throttling": "Throttled",
	} {
		c := &cloud{answers: map[string]answer{"GetCallerIdentity": caller(user), "ListGroups": {http.StatusOK, groups}}}
		c.refuseAfter = "ListGroups"
		c.refusal = fmt.Errorf("assume the role: %w", &smithy.GenericAPIError{Code: code, Message: "made up"})
		session, err := open(t, c, nil)
		if err != nil {
			t.Fatalf("Open gave the error %v", err)
		}
		var last error
		for record, err := range session.Collect(t.Context(), plugin.Unit{CollectorId: "aws.iam.group", PartitionId: "aws", SubAccountId: accountId}) {
			if last = err; err == nil {
				t.Errorf("%s: Collect gave the record %+v, want none", code, record)
			}
		}
		if plugin.ErrorCode(last) != want {
			t.Errorf("%s: Collect ended with %v, want the code %s", code, last, want)
		}
	}
}

// TestSignInThatIsRefused covers the same for a session that never was: a role that the
// identity may not take is no matter of signing in again.
func TestSignInThatIsRefused(t *testing.T) {
	t.Parallel()

	for _, code := range []string{"AccessDenied", "ForbiddenException"} {
		c := &cloud{refusal: &smithy.GenericAPIError{Code: code, Message: "made up"}}
		if _, err := open(t, c, nil); plugin.ErrorCode(err) != "AccessDenied" {
			t.Errorf("%s: Open gave the error %v, want the code AccessDenied", code, err)
		}
	}
}

// TestUnitsAtTheSameTime covers "Session" in the provider contract of the design: the units of
// a scan share a session. The race detector finds what is not guarded.
func TestUnitsAtTheSameTime(t *testing.T) {
	t.Parallel()

	c := &cloud{answers: map[string]answer{"GetCallerIdentity": caller(user)}}
	session, err := open(t, c, nil)
	if err != nil {
		t.Fatalf("Open gave the error %v", err)
	}
	var units sync.WaitGroup
	for _, region := range []string{"us-east-1", "cn-north-1", "us-west-2", "cn-north-1"} {
		units.Go(func() {
			for _, err := range session.Collect(t.Context(), plugin.Unit{CollectorId: "aws.iam.group", SubAccountId: accountId, RegionId: region}) {
				if !errors.Is(err, plugin.ErrUnavailable) {
					t.Errorf("Collect gave the error %v, want plugin.ErrUnavailable", err)
				}
			}
		})
	}
	units.Wait()
	slices.Sort(c.asked)
	want := []string{"ListGroups iam.amazonaws.com", "ListGroups iam.amazonaws.com", "ListGroups iam.cn-north-1.amazonaws.com.cn", "ListGroups iam.cn-north-1.amazonaws.com.cn"}
	if got := slices.DeleteFunc(c.asked, func(one string) bool { return strings.HasPrefix(one, "GetCaller") }); !slices.Equal(got, want) {
		t.Errorf("the units asked %q, want %q: each unit asks in its own Region", got, want)
	}
}

// TestTimeOuts covers "Errors" in the provider contract of the design: a network that does not
// answer is Unavailable, and a deadline of the core's own that passed is Internal.
func TestTimeOuts(t *testing.T) {
	t.Parallel()

	silent := &cloud{refusal: &smithyhttp.RequestSendError{Err: context.DeadlineExceeded}}
	if _, err := open(t, silent, nil); plugin.ErrorCode(err) != "Unavailable" {
		t.Errorf("with a silent sign-in Open gave the error %v, want the code Unavailable", err)
	}
	if _, err := open(t, &cloud{refusal: fmt.Errorf("find credentials: %w", context.DeadlineExceeded)}, nil); plugin.ErrorCode(err) != "CredentialsExpired" {
		t.Errorf("with a silent machine role Open gave the error %v, want the code CredentialsExpired", err)
	}
	passed, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer cancel()
	provider := aws.NewWith(func(context.Context, string) (sdk.Config, error) {
		return sdk.Config{HTTPClient: silent, RetryMaxAttempts: 1, Credentials: silent, Region: "us-east-1"}, nil
	})
	if _, err := provider.Open(passed, nil); plugin.ErrorCode(err) != "Internal" {
		t.Errorf("after its deadline Open gave the error %v, want the code Internal", err)
	}
	if _, err := aws.Classify("GetCage", &smithyhttp.RequestSendError{Err: context.DeadlineExceeded}); plugin.ErrorCode(err) != "Unavailable" {
		t.Errorf("a call to a silent network is the error %v, want the code Unavailable", err)
	}
	for _, cut := range []error{io.ErrUnexpectedEOF, &net.OpError{Op: "read", Err: syscall.ECONNRESET}} {
		if _, err := aws.Classify("GetCage", &smithy.DeserializationError{Err: cut}); plugin.ErrorCode(err) != "Unavailable" {
			t.Errorf("an answer that is cut off is the error %v, want the code Unavailable", err)
		}
	}
}

// TestAnAnswerThatDoesNotCome covers "Time-outs" under "Operations" in the design: a call whose
// answer does not come, or not all of it, ends, and is Unavailable. The clock is fake. The
// connections are pipes, and the rest is the client that the plugin signs in with.
func TestAnAnswerThatDoesNotCome(t *testing.T) {
	home := t.TempDir()
	write(t, home+"/config", "[profile me]\nregion = us-east-1\n")
	write(t, home+"/credentials", "[me]\naws_access_key_id = made-up\naws_secret_access_key = made-up\n")
	t.Setenv("AWS_CONFIG_FILE", home+"/config")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", home+"/credentials")
	loaded, err := aws.LoadConfig(t.Context(), "me")
	if err != nil {
		t.Fatalf("read the configuration: %v", err)
	}
	client, is := loaded.HTTPClient.(*awshttp.BuildableClient)
	if !is {
		t.Fatalf("the client is a %T, want the SDK's own", loaded.HTTPClient)
	}
	loaded.BaseEndpoint = sdk.String("http://zoo.example.com")

	const half = "HTTP/1.1 200 OK\r\nContent-Type: text/xml\r\nContent-Length: 1000\r\n\r\n<ListUsersResponse>"
	for name, answer := range map[string]string{"nothing": "", "half an answer": half} {
		synctest.Test(t, func(t *testing.T) {
			mine := loaded.Copy()
			mine.HTTPClient = client.WithTransportOptions(func(transport *http.Transport) {
				transport.DialContext = func(context.Context, string, string) (net.Conn, error) {
					near, far := net.Pipe()
					go answerAndWait(t, far, answer)
					return near, nil
				}
			})
			began := time.Now()
			_, err := iam.NewFromConfig(mine).ListUsers(t.Context(), nil)
			if _, sorted := aws.Classify("ListUsers", err); plugin.ErrorCode(sorted) != "Unavailable" {
				t.Errorf("with %s the call gave the error %v, want the code Unavailable", name, sorted)
			}
			// Three tries of a minute, and the waits between them.
			if took := time.Since(began); took < 3*time.Minute || took > 4*time.Minute {
				t.Errorf("with %s the call took %s, want 3 to 4 minutes", name, took)
			}
		})
	}
}

// answerAndWait reads one request, writes the answer, and waits until the other side closes.
func answerAndWait(t *testing.T, connection net.Conn, answer string) {
	t.Helper()

	request, err := http.ReadRequest(bufio.NewReader(connection))
	if err != nil {
		t.Errorf("read the request: %v", err)
		return
	}
	// Go's client closes a connection that answers before it has the whole request.
	for _, step := range []func() error{
		func() error { _, err := io.Copy(io.Discard, request.Body); return err },
		func() error { _, err := io.WriteString(connection, answer); return err },
		func() error { _, err := io.Copy(io.Discard, connection); return err },
		connection.Close,
	} {
		if err := step(); err != nil {
			t.Errorf("answer the request: %v", err)
			return
		}
	}
}

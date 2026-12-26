package aws_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	metric "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/servicequotas"
	"github.com/aws/aws-sdk-go-v2/service/servicequotas/types"
	"github.com/aws/smithy-go"
	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/aws"
	"github.com/icearp/disco-aws/internal/services"
)

// quotas is a made-up Service Quotas: the pages of each service it has.
type quotas map[string][][]types.ServiceQuota

// ListServiceQuotas answers with one page. The token is as long as the pages that were read.
func (q quotas) ListServiceQuotas(_ context.Context, input *servicequotas.ListServiceQuotasInput, _ ...func(*servicequotas.Options)) (*servicequotas.ListServiceQuotasOutput, error) {
	pages, has := q[*input.ServiceCode]
	if !has {
		return nil, &types.NoSuchResourceException{}
	}
	if pages == nil {
		return nil, &smithy.GenericAPIError{Code: "AccessDeniedException"}
	}
	at := len(sdk.ToString(input.NextToken))
	if pages[at] == nil {
		return nil, &types.NoSuchResourceException{}
	}
	answer := &servicequotas.ListServiceQuotasOutput{Quotas: pages[at]}
	if at+1 < len(pages) {
		answer.NextToken = sdk.String(strings.Repeat("x", at+1))
	}
	return answer, nil
}

// counted returns a quota whose usage is a metric with a statistic.
func counted(code, statistic string) types.ServiceQuota {
	return types.ServiceQuota{
		QuotaCode: &code, QuotaName: sdk.String("Cages"), ServiceCode: sdk.String("ec2"), Unit: sdk.String("None"), Value: sdk.Float64(5), Adjustable: true,
		UsageMetric: &types.MetricInfo{
			MetricNamespace: sdk.String("AWS/Usage"), MetricName: sdk.String("ResourceCount"), MetricStatisticRecommendation: &statistic,
			MetricDimensions: map[string]string{"Resource": code, "Type": "Resource"},
		},
	}
}

// measured is a made-up CloudWatch, in which birds were never counted, and all else twice.
func measured(now time.Time) aws.Measure {
	return func(_ context.Context, input *cloudwatch.GetMetricStatisticsInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricStatisticsOutput, error) {
		of := map[string]string{}
		for _, one := range input.Dimensions {
			of[*one.Name] = *one.Value
		}
		recent := input.EndTime.Equal(now) && input.StartTime.Equal(now.Add(-15*time.Minute)) && *input.Period == 60
		if !recent || *input.Namespace != "AWS/Usage" || *input.MetricName != "ResourceCount" || of["Type"] != "Resource" || !slices.Equal(input.Statistics, []metric.Statistic{metric.StatisticMaximum}) {
			return nil, errors.New("the made-up CloudWatch has no such metric")
		}
		if of["Resource"] == "L-birds" {
			return &cloudwatch.GetMetricStatisticsOutput{}, nil
		}
		return &cloudwatch.GetMetricStatisticsOutput{Datapoints: []metric.Datapoint{
			{Timestamp: sdk.Time(now.Add(-2 * time.Minute)), Maximum: sdk.Float64(3)}, {Timestamp: sdk.Time(now.Add(-7 * time.Minute)), Maximum: sdk.Float64(4)},
		}}, nil
	}
}

// TestQuotas covers "Quotas come from one hand-written collector" under "Rules beyond the
// engine" in the design: every page of every service, the usage where AWS counts resources, and
// the quotas of the whole account apart from those of a Region.
func TestQuotas(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	global := types.ServiceQuota{QuotaCode: sdk.String("L-all"), ServiceCode: sdk.String("iam"), Value: sdk.Float64(1), GlobalQuota: true}
	listed := quotas{
		"ec2": {{counted("L-cages", "Maximum")}, {counted("L-birds", "Maximum"), counted("L-calls", "Sum")}},
		"iam": {{global}},
	}
	quota := func(code string, usage *float64) plugin.Record {
		return plugin.Quota{QuotaId: code, QuotaName: "Cages", ApiService: "ec2", SubAccountId: accountId, RegionId: "us-east-1", QuotaLimit: 5, QuotaUsage: usage, QuotaUnit: "None", Adjustable: true}
	}
	for region, want := range map[string][]plugin.Record{
		"us-east-1": {quota("L-cages", sdk.Float64(3)), quota("L-birds", nil), quota("L-calls", nil), plugin.Complete{}},
		"":          {plugin.Quota{QuotaId: "L-all", ApiService: "iam", SubAccountId: accountId, QuotaLimit: 1}, plugin.Complete{}},
	} {
		var got []plugin.Record
		for record, err := range aws.Quotas(t.Context(), plugin.Unit{SubAccountId: accountId, RegionId: region}, listed, measured(now), now) {
			if err != nil {
				t.Fatalf("the quotas of %q ended with the error %v", region, err)
			}
			got = append(got, record)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("the quotas of %q are\n%+v\nwant\n%+v", region, got, want)
		}
	}
}

// TestQuotasThatFail covers the same rule where AWS does not answer: the unit ends with the
// error, and never with the claim that it sent every quota.
func TestQuotasThatFail(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	unknown := counted("L-cages", "Maximum")
	unknown.UsageMetric.MetricNamespace = sdk.String("AWS/Other")
	noValue := func(code types.ErrorCode) quotas {
		return quotas{"ec2": {{{QuotaCode: sdk.String("L-1"), ErrorReason: &types.ErrorReason{ErrorCode: code, ErrorMessage: sdk.String("made up")}}}}}
	}
	for name, test := range map[string]struct {
		listed quotas
		is     error
		says   string
	}{
		"AListThatIsDenied": {quotas{"iam": nil}, plugin.ErrAccessDenied, "iam"},
		"AMetricThatFails":  {quotas{"ec2": {{unknown}}}, nil, "L-cages"},
		"NoValueYet":        {noValue(types.ErrorCodeDependencyThrottlingError), plugin.ErrThrottled, "made up"},
		"NoValueDenied":     {noValue(types.ErrorCodeDependencyAccessDeniedError), plugin.ErrAccessDenied, "made up"},
		"NoValueOfAService": {noValue(types.ErrorCodeDependencyServiceError), plugin.ErrUnavailable, "made up"},
		"NoValueOfAWS":      {noValue(types.ErrorCodeServiceQuotaNotAvailableError), plugin.ErrUnavailable, "made up"},
		"AbsentOnPageTwo":   {quotas{"ec2": {{}, nil}}, nil, "list the quotas of ec2"},
		"OnlyOfTheAccount":  {quotas{"iam": {{{QuotaCode: sdk.String("L-1"), Value: sdk.Float64(1), GlobalQuota: true}}}}, nil, "no quota of any service"},
		"NoServiceAtAll":    {quotas{}, nil, "no quota of any service"},
		"NoValueNoReason":   {quotas{"ec2": {{{QuotaCode: sdk.String("L-1")}}}}, nil, "L-1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var last error
			for record, err := range aws.Quotas(t.Context(), plugin.Unit{SubAccountId: accountId, RegionId: "us-east-1"}, test.listed, measured(now), now) {
				if _, claims := record.(plugin.Complete); claims {
					t.Error("the unit claims to be complete")
				}
				last = err
			}
			if last == nil || test.is != nil && !errors.Is(last, test.is) || !strings.Contains(last.Error(), test.says) {
				t.Errorf("the unit ended with the error %v, want %v with %q in it", last, test.is, test.says)
			}
		})
	}
}

// TestTheQuotaUnits runs both collectors of quotas of the catalog through a session: each asks its
// Region, and outside the partition aws the one of the whole account is not supported.
func TestTheQuotaUnits(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ arn, collector, region, host string }{
		{user, "aws.servicequotas.quota", "us-west-2", "servicequotas.us-west-2.amazonaws.com"},
		{user, "aws.servicequotas.globalquota", "", "servicequotas.us-east-1.amazonaws.com"},
		{strings.Replace(user, "arn:aws:", "arn:aws-cn:", 1), "aws.servicequotas.globalquota", "", ""},
	} {
		has := func(one plugin.Collector) bool {
			return one.CollectorId == test.collector && len(one.ResourceTypes) == 0 && (one.Level == plugin.PerRegion) == (test.region != "") &&
				slices.Equal(one.Permissions, []string{"servicequotas:ListServiceQuotas", "cloudwatch:GetMetricStatistics"})
		}
		if !slices.ContainsFunc(aws.New().Descriptor().Collectors, has) {
			t.Errorf("the catalog has no %s of that level with its two permissions and no resource type", test.collector)
		}
		c := &cloud{answers: map[string]answer{"GetCallerIdentity": caller(test.arn)}}
		session, err := open(t, c, nil)
		if err != nil {
			t.Fatalf("Open gave the error %v", err)
		}
		want := plugin.ErrUnavailable
		if test.host == "" {
			want = plugin.ErrUnsupported
		}
		var last error
		for _, err := range session.Collect(t.Context(), plugin.Unit{CollectorId: test.collector, SubAccountId: accountId, RegionId: test.region}) {
			last = err
		}
		if !errors.Is(last, want) {
			t.Errorf("%s ended with the error %v, want %v", test.collector, last, want)
		}
		if asked := c.asked[1:]; test.host == "" && len(asked) != 0 || test.host != "" && !slices.ContainsFunc(asked, func(one string) bool { return strings.HasSuffix(one, " "+test.host) }) {
			t.Errorf("%s asked %q, want %q", test.collector, asked, test.host)
		}
	}
}

// TestEveryServiceHasItsQuotas fails for a generated service that nobody has looked up in
// Service Quotas: its quotas would be missing, and nothing would say so.
func TestEveryServiceHasItsQuotas(t *testing.T) {
	t.Parallel()

	// None of these has a code of its own in the answer of ListServices of December 26, 2026.
	without := []string{"lambdacore", "lambdamicrovms", "lambdaweb", "s3control"}
	for _, service := range services.All() {
		if !slices.Contains(aws.QuotaServices(), service.Name) && !slices.Contains(without, service.Name) {
			t.Errorf("no quota of the service %s is collected. Look for it with ListServices, and add it to quotaServices or to this test", service.Name)
		}
	}
}

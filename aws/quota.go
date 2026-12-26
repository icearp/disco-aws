package aws

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"time"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	metric "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/servicequotas"
	"github.com/aws/aws-sdk-go-v2/service/servicequotas/types"
	"github.com/icearp/disco/plugin"
)

// The collectors of quotas. A quota of the whole account is listed in one Region only, so it
// has a collector of its own, and a scan of other Regions finds it too.
const (
	regionQuotas = "aws.servicequotas.quota"
	globalQuotas = "aws.servicequotas.globalquota"
)

// The time in which a usage is looked for, and the time that one figure of the answer covers.
// Measured on December 26, 2026: AWS counts resources each 5 minutes and when their number
// changes, and stops soon after the last one is gone. So an older count says little, and a
// longer period would give the most there was in it and not the last count.
const (
	usageWindow = 15 * time.Minute
	usagePeriod = time.Minute
)

var (
	errNoValue = errors.New("AWS lists a quota without its value")
	errNoQuota = errors.New("AWS lists no quota of any service for this Region, or for the account where the unit has no Region")

	// errPartition is the error of the account's quotas outside the partition aws.
	errPartition = errors.New("disco-aws does not know which Region lists the quotas of the whole account in this partition")
)

// quotaServices returns the services whose quotas are collected, by their code in Service
// Quotas. They are those that the generated collectors cover: EC2's API has several codes.
func quotaServices() []string {
	return []string{"ebs", "ec2", "ec2-ipam", "iam", "kms", "lambda", "rds", "s3", "vpc"}
}

// quotaCollectors returns the catalog's entries for quotas. They have no resource type, which
// tells the core that they send quotas.
func quotaCollectors() []plugin.Collector {
	regional := plugin.Collector{
		CollectorId: regionQuotas, ApiService: "servicequotas", ServiceName: "Service Quotas", Level: plugin.PerRegion,
		Permissions: []string{"servicequotas:ListServiceQuotas", "cloudwatch:GetMetricStatistics"},
	}
	global := regional
	global.CollectorId, global.Level = globalQuotas, plugin.PerSubAccount
	return []plugin.Collector{regional, global}
}

// quotaReader reads the quotas that one Region lists.
type quotaReader struct {
	list    servicequotas.ListServiceQuotasAPIClient
	measure func(context.Context, *cloudwatch.GetMetricStatisticsInput, ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricStatisticsOutput, error)
	now     func() time.Time
}

// collectQuotas sends the quotas of a unit's Region, or those of the whole account for a unit
// without one.
func (s *session) collectQuotas(ctx context.Context, unit plugin.Unit) iter.Seq2[plugin.Record, error] {
	if unit.RegionId == "" && s.partition != "aws" {
		return func(yield func(plugin.Record, error) bool) {
			yield(nil, fmt.Errorf("%w: %w", plugin.ErrUnsupported, errPartition))
		}
	}
	config := s.config.Copy()
	config.Region = cmp.Or(unit.RegionId, homeRegion)
	reader := quotaReader{list: servicequotas.NewFromConfig(config), measure: cloudwatch.NewFromConfig(config).GetMetricStatistics, now: time.Now}
	return reader.collect(ctx, unit)
}

// collect sends the quotas and the claim that they are all.
func (r quotaReader) collect(ctx context.Context, unit plugin.Unit) iter.Seq2[plugin.Record, error] {
	return func(yield func(plugin.Record, error) bool) {
		listed := 0
		for _, service := range quotaServices() {
			quotas, err := r.ofService(ctx, service)
			if err != nil {
				yield(nil, err)
				return
			}
			ofOtherScope := func(one types.ServiceQuota) bool { return one.GlobalQuota != (unit.RegionId == "") }
			quotas = slices.DeleteFunc(quotas, ofOtherScope)
			listed += len(quotas)
			for _, one := range quotas {
				quota, err := r.record(ctx, one, unit)
				if !yield(quota, err) || err != nil {
					return
				}
			}
		}
		if listed == 0 {
			// Each Region has some of the services, and each account has quotas of its own, so
			// this answer is wrong.
			yield(nil, errNoQuota)
			return
		}
		yield(plugin.Complete{}, nil)
	}
}

// ofService returns what AWS lists for a service. It is nothing where the Region lacks the
// service. AWS leaves out a quota whose value for the account it does not have, and lists its
// default elsewhere. The default is left out too, because it need not be the account's limit.
func (r quotaReader) ofService(ctx context.Context, service string) ([]types.ServiceQuota, error) {
	var quotas []types.ServiceQuota
	pages := servicequotas.NewListServiceQuotasPaginator(r.list, &servicequotas.ListServiceQuotasInput{ServiceCode: &service, MaxResults: sdk.Int32(100)})
	for first := true; pages.HasMorePages(); first = false {
		page, err := pages.NextPage(ctx)
		if _, isAbsent := errors.AsType[*types.NoSuchResourceException](err); isAbsent && first {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("list the quotas of %s: %w", service, inSession(err))
		}
		quotas = append(quotas, page.Quotas...)
	}
	return quotas, nil
}

// record returns a quota with its usage. One without a value is an error, because a quota that
// is left out would read as one that is gone.
func (r quotaReader) record(ctx context.Context, one types.ServiceQuota, unit plugin.Unit) (plugin.Record, error) {
	code := sdk.ToString(one.QuotaCode)
	if one.Value == nil {
		return nil, fmt.Errorf("the quota %s of %s: %w", code, sdk.ToString(one.ServiceCode), noValue(one.ErrorReason))
	}
	usage, err := r.usage(ctx, one.UsageMetric)
	if err != nil {
		return nil, fmt.Errorf("read the usage of the quota %s of %s: %w", code, sdk.ToString(one.ServiceCode), inSession(err))
	}
	return plugin.Quota{
		QuotaId: code, QuotaName: sdk.ToString(one.QuotaName), ApiService: sdk.ToString(one.ServiceCode),
		SubAccountId: unit.SubAccountId, RegionId: unit.RegionId,
		QuotaLimit: *one.Value, QuotaUsage: usage, QuotaUnit: sdk.ToString(one.Unit), Adjustable: one.Adjustable,
	}, nil
}

// noValue returns the error for a quota without a value, with AWS's reason where it gives one.
func noValue(reason *types.ErrorReason) error {
	if reason == nil {
		return errNoValue
	}
	err := fmt.Errorf("%w: %s: %s", errNoValue, reason.ErrorCode, sdk.ToString(reason.ErrorMessage))
	switch reason.ErrorCode {
	case types.ErrorCodeDependencyAccessDeniedError:
		return fmt.Errorf("%w: %w", plugin.ErrAccessDenied, err)
	case types.ErrorCodeDependencyThrottlingError:
		return fmt.Errorf("%w: %w", plugin.ErrThrottled, err)
	case types.ErrorCodeDependencyServiceError, types.ErrorCodeServiceQuotaNotAvailableError:
		return fmt.Errorf("%w: %w", plugin.ErrUnavailable, err)
	default:
		return err
	}
}

// usage returns the last value of the metric that a quota names, or nil where AWS reports none.
// A metric whose statistic is a sum counts the calls in a time, and says nothing of what an
// account has, so it is left out.
//
// GetMetricStatistics takes one metric a call, but AWS charges nothing for the first million
// calls in a month. GetMetricData takes 500 and is charged from the first one.
// Source: https://aws.amazon.com/cloudwatch/pricing/, read on December 26, 2026.
func (r quotaReader) usage(ctx context.Context, from *types.MetricInfo) (*float64, error) {
	if from == nil || sdk.ToString(from.MetricStatisticRecommendation) != string(metric.StatisticMaximum) {
		return nil, nil //nolint:nilnil // no usage is no error
	}
	now := r.now()
	asked := &cloudwatch.GetMetricStatisticsInput{
		Namespace: from.MetricNamespace, MetricName: from.MetricName, Statistics: []metric.Statistic{metric.StatisticMaximum},
		Period: sdk.Int32(int32(usagePeriod.Seconds())), StartTime: sdk.Time(now.Add(-usageWindow)), EndTime: &now,
	}
	for name, value := range from.MetricDimensions {
		asked.Dimensions = append(asked.Dimensions, metric.Dimension{Name: &name, Value: &value})
	}
	answer, err := r.measure(ctx, asked)
	if err != nil || len(answer.Datapoints) == 0 {
		return nil, err
	}
	last := slices.MaxFunc(answer.Datapoints, func(a, b metric.Datapoint) int { return sdk.ToTime(a.Timestamp).Compare(sdk.ToTime(b.Timestamp)) })
	return last.Maximum, nil
}

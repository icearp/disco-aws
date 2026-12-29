module github.com/icearp/disco-aws

go 1.27.0

toolchain go1.27.5

require (
	github.com/aws/aws-sdk-go-v2 v1.51.2
	github.com/aws/aws-sdk-go-v2/config v1.33.29
	github.com/aws/aws-sdk-go-v2/service/account v1.43.0
	github.com/aws/aws-sdk-go-v2/service/cloudwatch v1.79.3
	github.com/aws/aws-sdk-go-v2/service/ec2 v1.353.0
	github.com/aws/aws-sdk-go-v2/service/iam v1.71.0
	github.com/aws/aws-sdk-go-v2/service/kms v1.64.0
	github.com/aws/aws-sdk-go-v2/service/lambda v1.120.0
	github.com/aws/aws-sdk-go-v2/service/lambdacore v1.15.0
	github.com/aws/aws-sdk-go-v2/service/lambdamicrovms v1.14.0
	github.com/aws/aws-sdk-go-v2/service/lambdaweb v1.3.0
	github.com/aws/aws-sdk-go-v2/service/rds v1.137.0
	github.com/aws/aws-sdk-go-v2/service/s3 v1.118.0
	github.com/aws/aws-sdk-go-v2/service/s3control v1.83.0
	github.com/aws/aws-sdk-go-v2/service/servicequotas v1.45.3
	github.com/aws/aws-sdk-go-v2/service/sts v1.56.0
	github.com/aws/smithy-go v1.32.0
	github.com/icearp/disco/plugin v0.1.2
)

require (
	github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream v1.7.30 // indirect
	github.com/aws/aws-sdk-go-v2/credentials v1.21.10 // indirect
	github.com/aws/aws-sdk-go-v2/feature/ec2/imds v1.20.13 // indirect
	github.com/aws/aws-sdk-go-v2/internal/configsources v1.5.20 // indirect
	github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 v2.8.20 // indirect
	github.com/aws/aws-sdk-go-v2/internal/v4a v1.5.16 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding v1.13.32 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/checksum v1.11.17 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/presigned-url v1.14.20 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/s3shared v1.20.16 // indirect
	github.com/aws/aws-sdk-go-v2/service/signin v1.15.0 // indirect
	github.com/aws/aws-sdk-go-v2/service/sso v1.40.0 // indirect
	github.com/aws/aws-sdk-go-v2/service/ssooidc v1.45.0 // indirect
)

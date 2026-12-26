// Command gen writes the plans of disco-aws, and the Go code that carries them out, from AWS's
// published files. A plan is everything that is known about one resource type: how it is
// listed, read and identified.
//
// Run it from the root of the repository, as "go run ./gen". It gets each file that
// gen/inputs.lock names into gen/inputs/, and stops when a file is not the one that the
// list names. It then writes a plans.json for each API service below internal/services/, the
// Go code of the services that the generator is told to write code for, and gen/report.json,
// which sums the plans up. It writes nothing when a type cannot be
// planned.
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/icearp/disco-aws/gen/planner"
)

// fetchTimeout is how long one input may take. The largest is a few megabytes, so a longer
// wait means a server that no longer answers.
const fetchTimeout = 5 * time.Minute

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	p := repository(".")
	p.client = &http.Client{Timeout: fetchTimeout}
	err := p.run(ctx, os.Stdout)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// repository returns this repository, by the folder that is its root. Without an HTTP client it
// reads the inputs that are there and fetches none.
func repository(root string) project {
	return project{root: root, services: scope(), written: []string{"ec2", "iam", "kms", "lambda", "lambdacore", "lambdamicrovms", "lambdaweb", "rds", "s3", "s3control"}}
}

// scope returns the services whose resource types are planned. The project owner chooses
// them.
func scope() []planner.Service {
	return []planner.Service{
		{Namespace: "AWS::EC2::", Prefix: "ec2"},
		{Namespace: "AWS::IAM::", Prefix: "iam"},
		{Namespace: "AWS::KMS::", Prefix: "kms"},
		{Namespace: "AWS::Lambda::", Prefix: "lambda"},
		{Namespace: "AWS::RDS::", Prefix: "rds"},
		{Namespace: "AWS::S3::", Prefix: "s3"},
	}
}

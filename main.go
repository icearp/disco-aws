// Command disco-aws is the plugin with which disco scans AWS accounts. disco starts it, and
// speaks with it over its standard input and output.
package main

import (
	"fmt"
	"os"

	"github.com/icearp/disco/plugin"

	"github.com/icearp/disco-aws/aws"
)

func main() {
	if err := plugin.Serve(aws.New()); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

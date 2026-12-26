// Command gen gets AWS's published files, which the generated code of disco-aws is to be
// written from.
//
// Run it from the root of the repository, as "go run ./gen". It gets each file that
// gen/inputs.lock names into gen/inputs/, and stops when a file is not the one that the
// list names.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/icearp/disco-aws/gen/lock"
)

// fetchTimeout is how long one input may take. The largest is a few megabytes, so a longer
// wait means a server that no longer answers.
const fetchTimeout = 5 * time.Minute

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	folder := lock.Folder{Dir: "gen/inputs", Client: &http.Client{Timeout: fetchTimeout}}
	err := run(ctx, "gen/inputs.lock", folder, os.Stdout)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// run gets the inputs that a list names into a folder.
func run(ctx context.Context, list string, folder lock.Folder, out io.Writer) error {
	inputs, err := lock.Read(list)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w. Run the generator from the root of the repository, as \"go run ./gen\"", err)
	}
	if err != nil {
		return fmt.Errorf("get the inputs: %w", err)
	}
	for _, input := range inputs {
		if _, err := folder.Path(ctx, input); err != nil {
			return fmt.Errorf("get the inputs: %w", err)
		}
	}
	if _, err := fmt.Fprintf(out, "%d inputs are the files that %s names.\n", len(inputs), list); err != nil {
		return fmt.Errorf("write to the output: %w", err)
	}
	return nil
}

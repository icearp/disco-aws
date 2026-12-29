// Command release packs the plugin's executable for a release: the archive with the licences of
// what is linked into it, and the manifest that disco checks. It signs and publishes nothing.
//
// The same source and the same Go give the same bytes, so that a release can be compared with a
// build on another machine.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/icearp/disco-aws/aws"
)

func main() {
	folder := flag.String("folder", "dist", "the `FOLDER` that has the executable, and gets the archive and the manifest")
	version := flag.String("version", "", "the `VERSION` of the release, such as 1.2.3")
	flag.Parse()
	if err := run(context.Background(), *folder, *version); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// run packs the executable that is in the folder already, for Linux on x64.
func run(ctx context.Context, folder, version string) error {
	if err := checkVersion(version); err != nil {
		return err
	}
	descriptor := aws.New().Descriptor()
	of := plugin{Key: descriptor.Key, ContractVersion: descriptor.ContractVersion, Version: version, OS: "linux", Arch: "amd64"}
	licence, err := os.ReadFile("LICENSE")
	if err != nil {
		return fmt.Errorf("read the plugin's own licence; run this from the top of the repository: %w", err)
	}
	notices, err := noticesOf(ctx, of.OS, of.Arch)
	if err != nil {
		return err
	}
	return pack(filepath.Clean(folder), of, []file{{Name: "LICENSE", Content: licence}, {Name: "NOTICES", Content: notices}})
}

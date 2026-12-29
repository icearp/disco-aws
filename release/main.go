// Command release makes what a release of the plugin has but for its signature: the executable,
// the archive with the licences of what is linked into it, the manifest that disco checks, and
// their SHA-256 values. It signs and publishes nothing.
//
// It builds a clean checkout with one Go and with fixed settings, whatever the environment says,
// so that a release can be compared with a build on another machine.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"

	"github.com/icearp/disco-aws/aws"
)

// errThere is the error for a folder that has another build.
var errThere = errors.New("the folder is there from another build; delete it, and run this again")

func main() {
	folder := flag.String("folder", "dist", "the `FOLDER` to make")
	version := flag.String("version", os.Getenv("RELEASE_VERSION"), "the `VERSION` of the release, such as 1.2.3 (default: that of the environment variable RELEASE_VERSION)")
	flag.Parse()
	if err := run(context.Background(), *folder, *version); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// run makes the folder of a release from the checkout that is the working directory. What can be
// refused is refused before the build.
func run(ctx context.Context, folder, version string) error {
	if err := checkVersion(version); err != nil {
		return err
	}
	if _, err := os.Lstat(folder); !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(fmt.Errorf("%w: %s", errThere, folder), err)
	}
	if err := checkClean(ctx, "."); err != nil {
		return err
	}
	if err := checkGo(ctx); err != nil {
		return err
	}
	return finish(folder, func(unfinished string) error { return fill(ctx, unfinished, version) })
}

// finish has a function fill a folder, which gets its name only when that is done.
func finish(folder string, fill func(unfinished string) error) error {
	unfinished, err := os.MkdirTemp(".", folder+"-unfinished-")
	if err != nil {
		return fmt.Errorf("make a folder: %w", err)
	}
	if err = fill(unfinished); err == nil {
		err = os.Rename(unfinished, folder)
	}
	if err != nil {
		return errors.Join(fmt.Errorf("make the release: %w", err), os.RemoveAll(unfinished))
	}
	return nil
}

// fill builds the plugin for Linux on x64 into a folder, and packs it there.
func fill(ctx context.Context, folder, version string) error {
	descriptor := aws.New().Descriptor()
	of := plugin{Key: descriptor.Key, ContractVersion: descriptor.ContractVersion, Version: version, OS: "linux", Arch: "amd64"}
	if err := build(ctx, folder, of); err != nil {
		return err
	}
	licence, err := os.ReadFile("LICENSE")
	if err != nil {
		return fmt.Errorf("read the plugin's own licence: %w", err)
	}
	notices, err := noticesOf(ctx, of)
	if err != nil {
		return err
	}
	return pack(folder, of, []file{{Name: "LICENSE", Content: licence}, {Name: "NOTICES", Content: notices}})
}

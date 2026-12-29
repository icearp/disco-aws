// Command release makes what a release of the plugin has but for its signature, in the folder
// dist: the executable, the archive with the licences of what is linked into it, the manifest that
// disco checks, and their SHA-256 values. It signs and publishes nothing.
//
// It clones the commit that is checked out, and the clone's own copy of this program does the rest,
// with one Go and with fixed settings. So a release can be compared with a build on another machine.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/icearp/disco-aws/aws"
)

// finished is the folder that a release gets.
const finished = "dist"

// fillCommand is the argument with which the program in the clone is called. The folder to fill
// follows it.
const fillCommand = "fill"

// errThere is the error for a folder that has another build.
var errThere = errors.New("the folder " + finished + " is there from another build; delete it, and run this again")

func main() {
	ctx, version := context.Background(), os.Getenv("RELEASE_VERSION")
	var err error
	if len(os.Args) == 3 && os.Args[1] == fillCommand {
		err = fill(ctx, os.Args[2], version)
	} else {
		err = run(ctx, version, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// run makes a release of the checkout that is the working directory, and prints the SHA-256
// values. What can be refused is refused before the build.
func run(ctx context.Context, version string, out io.Writer) error {
	if err := checkVersion(version); err != nil {
		return err
	}
	if _, err := os.Lstat(finished); err == nil {
		return errThere
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("look for the folder of a release: %w", err)
	}
	if err := checkClean(ctx, "."); err != nil {
		return err
	}
	if err := checkGo(ctx, "."); err != nil {
		return err
	}
	if err := finish(func(unfinished string) error { return fillFromClone(ctx, unfinished) }); err != nil {
		return err
	}
	sums, err := os.ReadFile(filepath.Join(finished, "SHA256SUMS"))
	if err != nil {
		return fmt.Errorf("read what was made: %w", err)
	}
	if _, err = out.Write(sums); err != nil {
		return fmt.Errorf("print the SHA-256 values: %w", err)
	}
	return nil
}

// finish has a function fill a folder, which gets its name only when that is done.
func finish(fill func(unfinished string) error) error {
	unfinished, err := os.MkdirTemp(".", finished+"-unfinished-")
	if err != nil {
		return fmt.Errorf("make a folder: %w", err)
	}
	if err = fill(unfinished); err == nil {
		err = os.Rename(unfinished, finished)
	}
	if err != nil {
		return errors.Join(fmt.Errorf("make the release: %w", err), os.RemoveAll(unfinished))
	}
	return nil
}

// fillFromClone clones the commit, and has the clone's copy of this program fill a folder. A file
// that Git ignores or was told to overlook is not in a clone, and Go would compile it.
func fillFromClone(ctx context.Context, folder string) (err error) {
	folder, err = filepath.Abs(folder)
	if err != nil {
		return fmt.Errorf("find the folder of the release: %w", err)
	}
	source, err := os.MkdirTemp("", "disco-aws-release-")
	if err != nil {
		return fmt.Errorf("make a folder for the clone: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(source)) }()
	if err = clone(ctx, ".", source); err != nil {
		return err
	}
	_, err = goCommand(ctx, source, plugin{OS: runtime.GOOS, Arch: runtime.GOARCH}, "run", "./release", fillCommand, folder)
	return err
}

// fill builds the plugin for Linux on x64 from the source in the working directory into a folder,
// and packs it there.
func fill(ctx context.Context, folder, version string) error {
	descriptor := aws.New().Descriptor()
	of := plugin{Key: descriptor.Key, ContractVersion: descriptor.ContractVersion, Version: version, OS: "linux", Arch: "amd64"}
	if err := build(ctx, ".", folder, of); err != nil {
		return err
	}
	licence, err := os.ReadFile("LICENSE")
	if err != nil {
		return fmt.Errorf("read the plugin's own licence: %w", err)
	}
	notices, err := noticesOf(ctx, ".", of)
	if err != nil {
		return err
	}
	return pack(folder, of, []file{{Name: "LICENSE", Content: licence}, {Name: "NOTICES", Content: notices}})
}

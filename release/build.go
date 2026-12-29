package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

var (
	// errDirty is the error for a checkout that has changes, which the release would not have.
	errDirty = errors.New("the checkout has changes that are not committed")

	// errOtherGo is the error for a Go that go.mod does not name.
	errOtherGo = errors.New("this is not the Go that go.mod names")
)

// pluginPackage is the package of the plugin's executable.
const pluginPackage = "github.com/icearp/disco-aws"

// without returns the variables whose names start with none of the prefixes, but for those kept.
func without(variables, prefixes, kept []string) []string {
	return slices.DeleteFunc(slices.Clone(variables), func(variable string) bool {
		name, _, _ := strings.Cut(variable, "=")
		return !slices.Contains(kept, name) && slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) })
	})
}

// goCommand runs go in a folder and returns what it prints. Of the variables that Go reads, it
// passes on those that say where Go's files are and where modules come from. Every other can
// change what is built, and so can Go's own settings file and a go.work.
func goCommand(ctx context.Context, folder string, of plugin, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, "go", args...) //nolint:gosec // the arguments are those of this program
	command.Env = append(without(os.Environ(), []string{"GO", "CGO_"}, []string{"GOPATH", "GOMODCACHE", "GOCACHE", "GOPROXY"}),
		"GOENV=off", "GOWORK=off", "GOTOOLCHAIN="+runtime.Version(), "GOOS="+of.OS, "GOARCH="+of.Arch, "CGO_ENABLED=0")
	command.Dir, command.Stderr = folder, os.Stderr
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w: %s", args[0], err, output)
	}
	return output, nil
}

// git runs git in a folder and returns what it prints. The settings and the attributes of the user
// and of the machine do not count: they can change the line ends of what is checked out. Nor do
// Git's variables, which can name another checkout.
func git(ctx context.Context, folder string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, "git", append([]string{"-c", "core.attributesFile=" + os.DevNull}, args...)...) //nolint:gosec // the arguments are those of this program
	command.Env = append(without(os.Environ(), []string{"GIT_"}, nil), "GIT_CONFIG_NOSYSTEM=1", "GIT_ATTR_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	command.Dir, command.Stderr = folder, os.Stderr
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return output, nil
}

// clone clones the commit that is checked out in a folder into an empty one.
func clone(ctx context.Context, checkout, empty string) error {
	from, err := filepath.Abs(checkout)
	if err != nil {
		return fmt.Errorf("find the checkout: %w", err)
	}
	_, err = git(ctx, empty, "clone", "--quiet", from, ".")
	return err
}

// build builds the plugin's executable from its source into a folder, as disco-<key>. The commit
// is not in it: Go's stamp of it differs with the tags that a checkout has.
func build(ctx context.Context, source, folder string, of plugin) error {
	executable, err := filepath.Abs(filepath.Join(folder, "disco-"+of.Key))
	if err != nil {
		return fmt.Errorf("find the folder of the release: %w", err)
	}
	// go.sum has the hashes of what is downloaded. A module that was changed after that is found
	// by this command alone. It does not check Go itself: a changed Go shows only where the release
	// is compared with a build on another machine.
	if _, err = goCommand(ctx, source, of, "mod", "verify"); err != nil {
		return err
	}
	_, err = goCommand(ctx, source, of, "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", executable, pluginPackage)
	return err
}

// checkGo gives errOtherGo unless this program was built with the Go of the toolchain line.
func checkGo(ctx context.Context, checkout string) error {
	output, err := goCommand(ctx, checkout, plugin{OS: runtime.GOOS, Arch: runtime.GOARCH}, "mod", "edit", "-json")
	if err != nil {
		return err
	}
	var module struct {
		Toolchain string `json:"Toolchain"`
	}
	if err = json.Unmarshal(output, &module); err != nil {
		return fmt.Errorf("read go.mod: %w", err)
	}
	if module.Toolchain != runtime.Version() {
		return fmt.Errorf("%w: it names %q, and this is %s; run make release, which picks it", errOtherGo, module.Toolchain, runtime.Version())
	}
	return nil
}

// checkClean gives errDirty where Git reports a change in a checkout. The release is made of the
// commit, so it would lack the change.
func checkClean(ctx context.Context, checkout string) error {
	changes, err := git(ctx, checkout, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return err
	}
	if changes = bytes.TrimSpace(changes); len(changes) > 0 {
		return fmt.Errorf("%w; commit them or put them away:\n%s", errDirty, changes)
	}
	return nil
}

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
	// errDirty is the error for a checkout that is not exactly its commit.
	errDirty = errors.New("the checkout has changes that are not committed")

	// errOtherGo is the error for a Go that go.mod does not name.
	errOtherGo = errors.New("this is not the Go that go.mod names")
)

// pluginPackage is the package of the plugin's executable.
const pluginPackage = "github.com/icearp/disco-aws"

// environment returns the environment of a go command. Of the variables that Go reads, it keeps
// those that say where its files are and where modules come from, which go.sum checks. Every other
// can change what is built.
func environment(from []string, of plugin) []string {
	kept := []string{"GOPATH", "GOMODCACHE", "GOCACHE", "GOPROXY"}
	clean := slices.DeleteFunc(slices.Clone(from), func(variable string) bool {
		name, _, _ := strings.Cut(variable, "=")
		return (strings.HasPrefix(name, "GO") || strings.HasPrefix(name, "CGO_")) && !slices.Contains(kept, name)
	})
	return append(clean,
		"GOENV=off", "GOWORK=off", "GOFLAGS=-mod=readonly", "GOTOOLCHAIN="+runtime.Version(),
		"GOOS="+of.OS, "GOARCH="+of.Arch, "GOAMD64=v1", "GOFIPS140=off", "GOEXPERIMENT=", "CGO_ENABLED=0",
	)
}

// goCommand runs go with fixed settings, and returns what it prints.
func goCommand(ctx context.Context, of plugin, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, "go", args...) //nolint:gosec // the arguments are those of this program
	command.Env, command.Stderr = environment(os.Environ(), of), os.Stderr
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w", args[0], err)
	}
	return output, nil
}

// build builds the plugin's executable into a folder, as disco-<key>. The commit is not in it:
// Go's stamp of it differs with the tags that a checkout has.
func build(ctx context.Context, folder string, of plugin) error {
	_, err := goCommand(ctx, of, "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", filepath.Join(folder, "disco-"+of.Key), pluginPackage)
	return err
}

// checkGo gives errOtherGo unless this program was built with the Go of the toolchain line.
func checkGo(ctx context.Context) error {
	output, err := goCommand(ctx, plugin{OS: runtime.GOOS, Arch: runtime.GOARCH}, "mod", "edit", "-json")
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
		return fmt.Errorf("%w: it names %s, and this is %s; run make release, which picks it", errOtherGo, module.Toolchain, runtime.Version())
	}
	return nil
}

// checkClean gives errDirty where a checkout is not exactly its commit. A file that Git ignores
// does not count.
func checkClean(ctx context.Context, checkout string) error {
	status := exec.CommandContext(ctx, "git", "-C", checkout, "status", "--porcelain", "--untracked-files=all") //nolint:gosec // the folder is that of this program
	status.Stderr = os.Stderr
	changes, err := status.Output()
	if err != nil {
		return fmt.Errorf("ask Git for changes: %w", err)
	}
	if changes = bytes.TrimSpace(changes); len(changes) > 0 {
		return fmt.Errorf("%w; commit them or put them away:\n%s", errDirty, changes)
	}
	return nil
}

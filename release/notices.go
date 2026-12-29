package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
)

// errNoLicence is the error for a package that comes with no licence.
var errNoLicence = errors.New("no licence file")

// linked is a package that is linked into the plugin, as go list describes it.
type linked struct {
	ImportPath string  `json:"ImportPath"`
	Dir        string  `json:"Dir"`
	Standard   bool    `json:"Standard"`
	Module     *module `json:"Module"`
}

type module struct {
	Path    string `json:"Path"`
	Version string `json:"Version"`
	Dir     string `json:"Dir"`
	Main    bool   `json:"Main"`
}

// noticesOf returns the licences and notices of everything that is linked into the plugin on a
// platform, but for the plugin's own licence.
func noticesOf(ctx context.Context, goos, goarch string) ([]byte, error) {
	list := exec.CommandContext(ctx, "go", "list", "-deps", "-json=ImportPath,Dir,Standard,Module", "github.com/icearp/disco-aws")
	list.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
	list.Stderr = os.Stderr
	output, err := list.Output()
	if err != nil {
		return nil, fmt.Errorf("list the packages of the plugin: %w", err)
	}
	// By the title that each has in the text.
	files := map[string]string{"the Go standard library, LICENSE": filepath.Join(runtime.GOROOT(), "LICENSE")} //nolint:staticcheck // `go run` sets GOROOT, and the test runs under go test
	for packages := json.NewDecoder(bytes.NewReader(output)); ; {
		var one linked
		if err = packages.Decode(&one); errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read the list of packages: %w", err)
		}
		if one.Standard || one.Module == nil || one.Module.Main {
			continue
		}
		names, err := licenceFiles(one.Module.Dir, one.Dir)
		if err != nil {
			return nil, fmt.Errorf("the package %s: %w", one.ImportPath, err)
		}
		for _, name := range names {
			files[one.Module.Path+"@"+one.Module.Version+", "+name] = filepath.Join(one.Module.Dir, filepath.FromSlash(name))
		}
	}
	return joined(files)
}

// joined returns the texts of the files under their titles, in the order of the titles.
func joined(files map[string]string) ([]byte, error) {
	text := bytes.NewBufferString("The licences and notices of the software that is linked into this program.\n")
	for _, title := range slices.Sorted(maps.Keys(files)) {
		content, err := os.ReadFile(files[title])
		if err != nil {
			return nil, fmt.Errorf("read a licence: %w", err)
		}
		fmt.Fprintf(text, "\n== %s\n\n%s\n", title, bytes.TrimSpace(content))
	}
	return text.Bytes(), nil
}

// licenceFiles returns the licence and notice files that count for a package: those in its folder
// and in each folder above it, up to that of its module. The names are relative to root, the module's folder.
func licenceFiles(root, folder string) ([]string, error) {
	isNotice := regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|patents)([-._].*)?$`)
	within, err := filepath.Rel(root, folder)
	if err != nil {
		return nil, fmt.Errorf("find the package in its module: %w", err)
	}
	var names []string
	hasLicence := false
	for at := filepath.ToSlash(within); ; at = path.Dir(at) {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(at)))
		if err != nil {
			return nil, fmt.Errorf("look for a licence: %w", err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !isNotice.MatchString(entry.Name()) || path.Ext(entry.Name()) == ".go" {
				continue
			}
			names = append(names, path.Join(at, entry.Name()))
			hasLicence = hasLicence || !regexp.MustCompile(`(?i)^(notice|patents)`).MatchString(entry.Name())
		}
		if at == "." {
			break
		}
	}
	if !hasLicence {
		return nil, fmt.Errorf("%w in %s or above it", errNoLicence, folder)
	}
	slices.Sort(names)
	return names, nil
}

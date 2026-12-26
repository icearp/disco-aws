// Package lock reads the list of the generator's input files and gets each file, so that
// the generator never runs on a file other than the one the list names.
package lock

import (
	"crypto/sha256"
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// ErrBadLock is the error of a list that cannot be used: it is no JSON, has a member that
// an [Input] does not have, names no input, or has an entry that [Input] does not allow.
var ErrBadLock = errors.New("the list of inputs cannot be used")

// Input is one file that the generator reads.
type Input struct {
	// Name is the file's path below the folder of inputs, with forward slashes. It is
	// unique in the list, and the list is in its order.
	Name string `json:"Name"`

	// Source is the URL that the file came from, over HTTPS.
	Source string `json:"Source"`

	// Module and Version name the Go module whose release the file belongs to, and are
	// empty for a file that has no version upstream. Source is then in the module's
	// repository on GitHub, at the tag of that release.
	Module  string `json:"Module,omitempty"`
	Version string `json:"Version,omitempty"`

	// Fetched is the day a file with no version upstream was fetched, as YYYY-MM-DD.
	// The file at Source can be another one since.
	Fetched string `json:"Fetched,omitempty"`

	// Sha256 is the file's SHA-256 in lower-case hexadecimal digits.
	Sha256 string `json:"Sha256"`
}

// Read reads the list in a file. It gives [ErrBadLock] for a list that cannot
// be used.
func Read(list string) ([]Input, error) {
	text, err := os.ReadFile(list) //nolint:gosec // the generator's caller names the file
	if err != nil {
		return nil, fmt.Errorf("read the list of inputs: %w", err)
	}
	var inputs []Input
	if err := json.Unmarshal(text, &inputs, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrBadLock, list, err)
	}
	if len(inputs) == 0 {
		return nil, fmt.Errorf("%w: %s names no input", ErrBadLock, list)
	}
	for i, input := range inputs {
		if err := input.check(); err != nil {
			return nil, fmt.Errorf("%w: %s, the entry %q: %w", ErrBadLock, list, input.Name, err)
		}
		if i > 0 && inputs[i-1].Name >= input.Name {
			return nil, fmt.Errorf("%w: %s, the entry %q does not come after %q in order", ErrBadLock, list, input.Name, inputs[i-1].Name)
		}
	}
	return inputs, nil
}

// check returns what is wrong with an entry of the list.
func (i Input) check() error {
	if !filepath.IsLocal(filepath.FromSlash(i.Name)) || path.Clean(i.Name) != i.Name {
		return errors.New("its Name is no plain path below the folder of inputs")
	}
	if !isPlainURL(i.Source) {
		return fmt.Errorf("its Source %q is no plain https:// URL", i.Source)
	}
	if sum, err := hex.DecodeString(i.Sha256); err != nil || len(sum) != sha256.Size || i.Sha256 != strings.ToLower(i.Sha256) {
		return fmt.Errorf("its Sha256 %q is not %d lower-case hexadecimal digits", i.Sha256, 2*sha256.Size)
	}
	switch {
	case i.Module != "" && i.Version != "" && i.Fetched == "":
		return i.checkRelease()
	case i.Module == "" && i.Version == "" && i.Fetched != "":
		if _, err := time.Parse(time.DateOnly, i.Fetched); err != nil {
			return fmt.Errorf("the day it was Fetched: %w", err)
		}
		return nil
	default:
		return errors.New("it has to have either a Module and a Version, or the day it was Fetched")
	}
}

// isPlainURL reports whether text is an https URL whose path has no "..", with which it
// could name a file outside the folder that it starts with.
func isPlainURL(text string) bool {
	source, err := url.Parse(text)
	return err == nil && source.Scheme == "https" && path.Clean(source.Path) == source.Path
}

// checkRelease returns an error where Source is not at the tag of the entry's release. A
// module below the root of its repository has its folder in front of the version in the
// tag (https://go.dev/ref/mod#vcs-version). Without this check, an entry could name a new
// version and keep the file of the old one.
func (i Input) checkRelease() error {
	parts := strings.SplitN(i.Module, "/", 4)
	if len(parts) < 3 || parts[0] != "github.com" {
		return fmt.Errorf("its Module %q is not in a repository on GitHub", i.Module)
	}
	tag := i.Version
	if len(parts) == 4 {
		tag = parts[3] + "/" + tag
	}
	folder := "https://raw.githubusercontent.com/" + parts[1] + "/" + parts[2] + "/" + tag + "/"
	if !strings.HasPrefix(i.Source, folder) {
		return fmt.Errorf("its Source %q is not below %s, where its Module has the Version %s", i.Source, folder, i.Version)
	}
	return nil
}

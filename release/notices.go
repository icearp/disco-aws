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
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// errNoLicence is the error for a package that comes with no licence.
var errNoLicence = errors.New("no licence file")

// linked is a package that is linked into the plugin, as go list describes it.
type linked struct {
	ImportPath string   `json:"ImportPath"`
	Dir        string   `json:"Dir"`
	Root       string   `json:"Root"`
	Standard   bool     `json:"Standard"`
	Module     *module  `json:"Module"`
	GoFiles    []string `json:"GoFiles"`
	SFiles     []string `json:"SFiles"`
	HFiles     []string `json:"HFiles"`
}

type module struct {
	Path    string `json:"Path"`
	Version string `json:"Version"`
	Dir     string `json:"Dir"`
	Main    bool   `json:"Main"`
}

// noticesOf returns the licences and notices of what is linked into the plugin, but for the
// plugin's own licence: the files, and the notices that stand in the linked code. The source is
// the folder of the plugin's own.
func noticesOf(ctx context.Context, source string, of plugin) ([]byte, error) {
	output, err := goCommand(ctx, source, of, "list", "-deps", "-json=ImportPath,Dir,Root,Standard,Module,GoFiles,SFiles,HFiles", pluginPackage)
	if err != nil {
		return nil, err
	}
	texts := map[string]string{} // by title
	for packages := json.NewDecoder(bytes.NewReader(output)); ; {
		var one linked
		if err = packages.Decode(&one); errors.Is(err, io.EOF) {
			return joined(texts), nil
		}
		if err != nil {
			return nil, fmt.Errorf("read the list of packages: %w", err)
		}
		if one.Module != nil && one.Module.Main {
			continue
		}
		if err = one.addTo(texts); err != nil {
			return nil, fmt.Errorf("the package %s: %w", one.ImportPath, err)
		}
	}
}

// addTo adds the texts that count for a package.
func (l linked) addTo(texts map[string]string) error {
	name, root := "the Go standard library", l.Root
	names := []string{"LICENSE", "PATENTS"}
	if !l.Standard {
		var err error
		name, root = l.Module.Path+"@"+l.Module.Version, l.Module.Dir
		if names, err = licenceFiles(root, l.Dir); err != nil {
			return err
		}
	}
	for _, file := range names {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file))) //nolint:gosec // go list and the folder name it
		if err != nil {
			return fmt.Errorf("read a licence: %w", err)
		}
		texts[name+", "+file] = string(content)
	}
	for _, file := range slices.Concat(l.GoFiles, l.SFiles, l.HFiles) {
		source, err := os.ReadFile(filepath.Join(l.Dir, file)) //nolint:gosec // go list names it
		if err != nil {
			return fmt.Errorf("read the source: %w", err)
		}
		if notices := noticesIn(string(source)); len(notices) > 0 {
			texts[name+", in "+l.ImportPath+"/"+file] = strings.Join(notices, "\n\n")
		}
	}
	return nil
}

// noticesIn returns the comments of a source file that name a holder of the copyright other than
// the Go authors, whose notice is in Go's licence file. A comment is a run of lines that start
// with //, or what stands between /* and */.
func noticesIn(source string) []string {
	comment := regexp.MustCompile(`(?m)(^[ \t]*//[^\n]*\n)+|(?s:/\*.*?\*/)`)
	holder := regexp.MustCompile(`(?im)^.*copyright.*$`)
	var notices []string
	for _, text := range comment.FindAllString(source, -1) {
		others := slices.DeleteFunc(holder.FindAllString(text, -1), func(line string) bool {
			// The words also stand in a licence's own text, as in "the above copyright notice".
			return strings.Contains(line, "Go Authors") || !regexp.MustCompile(`(?i)copyright.*[0-9]{4}`).MatchString(line)
		})
		if len(others) > 0 {
			notices = append(notices, strings.TrimSpace(text))
		}
	}
	return notices
}

// joined returns the texts under their titles, in the order of the titles.
func joined(texts map[string]string) []byte {
	all := bytes.NewBufferString("The licences and notices of the software that is linked into this program.\n")
	for _, title := range slices.Sorted(maps.Keys(texts)) {
		fmt.Fprintf(all, "\n== %s\n\n%s\n", title, strings.TrimSpace(texts[title]))
	}
	return all.Bytes()
}

// licenceFiles returns the licence and notice files that count for a package: those in its folder
// and in each folder above it, up to that of its module. The names are relative to root, the
// module's folder.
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

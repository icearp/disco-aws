package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// packed packs an executable of a test into a new folder and returns the folder.
func packed(t *testing.T, executable []byte) string {
	t.Helper()

	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "disco-zoo"), executable, 0o600); err != nil {
		t.Fatal(err)
	}
	of := plugin{Key: "zoo", ContractVersion: "0.1", Version: "1.2.3", OS: "linux", Arch: "amd64"}
	if err := pack(folder, of, []file{{Name: "LICENSE", Content: []byte("mine")}, {Name: "NOTICES", Content: []byte("theirs")}}); err != nil {
		t.Fatalf("pack gave the error %v", err)
	}
	return folder
}

func read(t *testing.T, path string) []byte {
	t.Helper()

	content, err := os.ReadFile(path) //nolint:gosec // the test made it
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func sum(content []byte) string {
	hash := sha256.Sum256(content)
	return hex.EncodeToString(hash[:])
}

// TestPack covers "Plugin verification" in the design of disco: the manifest has the fields that
// disco asks for, and they are those of the archive that is there.
func TestPack(t *testing.T) {
	t.Parallel()

	executable := []byte("a program")
	folder := packed(t, executable)
	var manifest map[string]any
	if err := json.Unmarshal(read(t, filepath.Join(folder, "manifest.json")), &manifest); err != nil {
		t.Fatal(err)
	}
	archive := read(t, filepath.Join(folder, "disco-zoo_linux_amd64.tar.gz"))
	want := map[string]any{"Name": "zoo", "Version": "1.2.3", "ContractVersion": "0.1", "Archives": []any{map[string]any{
		"OS": "linux", "Arch": "amd64", "FileName": "disco-zoo_linux_amd64.tar.gz", "SHA256": sum(archive), "ExecutableSHA256": sum(executable),
	}}}
	got, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	wanted, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, wanted) {
		t.Errorf("the manifest is\n%s\nwant\n%s", got, wanted)
	}

	const sums = "%s  disco-zoo\n%s  disco-zoo_linux_amd64.tar.gz\n%s  manifest.json\n"
	if want := fmt.Sprintf(sums, sum(executable), sum(archive), sum(read(t, filepath.Join(folder, "manifest.json")))); string(read(t, filepath.Join(folder, "SHA256SUMS"))) != want {
		t.Errorf("SHA256SUMS is not\n%s", want)
	}
	contents := unpacked(t, archive)
	if len(contents) != 3 || contents["disco-zoo"] != "a program" || contents["LICENSE"] != "mine" || contents["NOTICES"] != "theirs" {
		t.Errorf("the archive holds %q", contents)
	}
}

// unpacked returns the files of an archive. Only the program may be executable.
func unpacked(t *testing.T, archive []byte) map[string]string {
	t.Helper()

	unzipped, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	contents := map[string]string{}
	entries := tar.NewReader(unzipped)
	for {
		entry, err := entries.Next()
		if errors.Is(err, io.EOF) {
			return contents
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(entries)
		if err != nil {
			t.Fatal(err)
		}
		contents[entry.Name] = string(content)
		if isProgram := strings.HasPrefix(entry.Name, "disco-"); entry.Typeflag != tar.TypeReg || (entry.FileInfo().Mode()&0o111 != 0) != isProgram {
			t.Errorf("the entry %s has the type %c and the mode %s", entry.Name, entry.Typeflag, entry.FileInfo().Mode())
		}
	}
}

// The owner compares a build of their own with that of the release workflow before a release, so
// the same executable must give the same bytes at any time and in any folder.
func TestPackGivesTheSameBytes(t *testing.T) {
	t.Parallel()

	first := packed(t, []byte("a program"))
	if err := os.Chtimes(filepath.Join(first, "disco-zoo"), time.Unix(1, 0), time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	second := packed(t, []byte("a program"))
	for _, name := range []string{"SHA256SUMS", "manifest.json", "disco-zoo_linux_amd64.tar.gz"} {
		if !bytes.Equal(read(t, filepath.Join(first, name)), read(t, filepath.Join(second, name))) {
			t.Errorf("%s differs between two runs", name)
		}
	}
	unzipped, err := gzip.NewReader(bytes.NewReader(read(t, filepath.Join(first, "disco-zoo_linux_amd64.tar.gz"))))
	if err != nil {
		t.Fatal(err)
	}
	entry, err := tar.NewReader(unzipped).Next()
	if err != nil {
		t.Fatal(err)
	}
	if !unzipped.ModTime.IsZero() || entry.ModTime.Unix() != 0 || entry.Uname != "" || entry.Uid != 0 {
		t.Errorf("the archive has the time %v, and its first entry the time %v and the owner %q %d", unzipped.ModTime, entry.ModTime, entry.Uname, entry.Uid)
	}
}

// disco refuses a release whose version has another form, after everything is signed.
func TestAVersionThatDiscoRefuses(t *testing.T) {
	t.Parallel()

	for _, version := range []string{"", "v1.2.3", "1.2", "1.2.3-rc.1", "01.2.3", "1.2.3\n"} {
		if err := checkVersion(version); !errors.Is(err, errVersion) {
			t.Errorf("the version %q gave the error %v, want errVersion", version, err)
		}
	}
	if err := checkVersion("0.10.3"); err != nil {
		t.Errorf("the version 0.10.3 gave the error %v", err)
	}
}

func TestLicenceFiles(t *testing.T) {
	t.Parallel()

	module := t.TempDir()
	deep := filepath.Join(module, "a", "b")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := licenceFiles(module, deep); !errors.Is(err, errNoLicence) {
		t.Errorf("a package with no licence gave the error %v, want errNoLicence", err)
	}
	for _, name := range []string{"NOTICE.txt", "a/COPYING", "a/b/LICENSE.md", "a/b/licence.go", "README"} {
		if err := os.WriteFile(filepath.Join(module, name), nil, fs.FileMode(0o600)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := licenceFiles(module, deep)
	if want := []string{"NOTICE.txt", "a/COPYING", "a/b/LICENSE.md"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("licenceFiles gave %q and the error %v, want %q", got, err, want)
	}
	// A notice alone gives nobody a right.
	if err = os.Remove(filepath.Join(module, "a", "COPYING")); err != nil {
		t.Fatal(err)
	}
	if _, err = licenceFiles(module, filepath.Join(module, "a")); !errors.Is(err, errNoLicence) {
		t.Errorf("a package with a notice alone gave the error %v, want errNoLicence", err)
	}
}

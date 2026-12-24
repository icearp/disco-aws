package lock_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/icearp/disco-aws/gen/lock"
)

// sum returns the SHA-256 of a text as the list writes it.
func sum(text string) string {
	hash := sha256.Sum256([]byte(text))
	return hex.EncodeToString(hash[:])
}

// model returns a good entry of a file with a version upstream.
func model(name string) lock.Input {
	return lock.Input{
		Name: name, Source: "https://raw.githubusercontent.com/example/sdk/service/a/v1.2.3/" + name,
		Module: "github.com/example/sdk/service/a", Version: "v1.2.3", Sha256: sum(name),
	}
}

// TestRead covers "Inputs with a version upstream" and "Inputs with no version upstream"
// in part 1 of "Provider plugin code structure" in the design: the list names each input
// with its version, or with the day it was fetched, and with its URL and SHA-256.
func TestRead(t *testing.T) {
	t.Parallel()

	dated := lock.Input{Name: "schemas.zip", Source: "https://example.com/schemas.zip", Fetched: "2026-12-03", Sha256: sum("s")}
	changed := func(change func(*lock.Input)) []lock.Input {
		input := model("models/a.json")
		change(&input)
		return []lock.Input{input}
	}
	cases := []struct {
		name string
		list any
		good bool
	}{
		{"AVersionedAndADatedInput", []lock.Input{model("models/a.json"), dated}, true},
		{"NoInput", []lock.Input{}, false},
		{"NoList", map[string]string{"Name": "a"}, false},
		{"AnUnknownMember", []any{struct {
			lock.Input
			Note string `json:"Note"`
		}{model("a"), "b"}}, false},
		{"OutOfOrder", []lock.Input{model("b"), model("a")}, false},
		{"OneNameTwice", []lock.Input{model("a"), model("a")}, false},
		{"NoName", changed(func(i *lock.Input) { i.Name = "" }), false},
		{"ANameOutsideTheFolder", changed(func(i *lock.Input) { i.Name = "../a.json" }), false},
		{"ANameThatIsNotPlain", changed(func(i *lock.Input) { i.Name = "models/./a.json" }), false},
		{"ASourceOfAnotherVersion", changed(func(i *lock.Input) { i.Version = "v1.2.4" }), false},
		{"ASourceOfAnotherModule", changed(func(i *lock.Input) { i.Module = "github.com/example/sdk/service/b" }), false},
		{"AModuleThatIsNotOnGitHub", changed(func(i *lock.Input) { i.Module = "example.com/example/sdk/service/a" }), false},
		{"ADayThatIsNone", []lock.Input{{Name: "a", Source: "https://example.com/a", Fetched: "last week", Sha256: sum("a")}}, false},
		{"ASumInUpperCase", changed(func(i *lock.Input) { i.Sha256 = strings.ToUpper(i.Sha256) }), false},
		{"ASourceThatLeavesItsTag", changed(func(i *lock.Input) { i.Source += "/../../v1.0.0/a.json" }), false},
		{"ASourceWithoutTLS", []lock.Input{{Name: "a", Source: "http://example.com/a", Fetched: "2026-12-03", Sha256: sum("a")}}, false},
		{"AShortSum", changed(func(i *lock.Input) { i.Sha256 = i.Sha256[2:] }), false},
		{"ASumThatIsNoNumber", changed(func(i *lock.Input) { i.Sha256 = "x" + i.Sha256[1:] }), false},
		{"NeitherVersionNorDay", changed(func(i *lock.Input) { i.Module, i.Version = "", "" }), false},
		{"AModuleWithNoVersion", changed(func(i *lock.Input) { i.Version = "" }), false},
		{"BothVersionAndDay", changed(func(i *lock.Input) { i.Fetched = "2026-12-03" }), false},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			text, err := json.Marshal(one.list)
			if err != nil {
				t.Fatalf("write the list: %v", err)
			}
			path := filepath.Join(t.TempDir(), "inputs.lock")
			if err = os.WriteFile(path, text, 0o600); err != nil {
				t.Fatalf("write the list: %v", err)
			}
			inputs, err := lock.Read(path)
			if one.good && (err != nil || len(inputs) != 2 || inputs[0] != model("models/a.json") || inputs[1] != dated) {
				t.Errorf("Read gave %+v and the error %v, want the two entries", inputs, err)
			}
			if !one.good && (!errors.Is(err, lock.ErrBadLock) || inputs != nil) {
				t.Errorf("Read gave %+v and the error %v, want nothing and lock.ErrBadLock", inputs, err)
			}
		})
	}
}

// TestReadOfOtherText covers the same for a file that is no list: text after the list is
// no part of it, so nothing says whether the list is whole.
func TestReadOfOtherText(t *testing.T) {
	t.Parallel()

	good, err := json.Marshal([]lock.Input{model("a")})
	if err != nil {
		t.Fatalf("write the list: %v", err)
	}
	for name, text := range map[string]string{"Empty": "", "TextAfterTheList": string(good) + " and more"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "inputs.lock")
			put(t, path, text)
			if inputs, err := lock.Read(path); !errors.Is(err, lock.ErrBadLock) || inputs != nil {
				t.Errorf("Read gave %+v and the error %v, want nothing and lock.ErrBadLock", inputs, err)
			}
		})
	}
}

// site serves one text for every request, with a status, and counts the requests.
type site struct {
	status int
	text   string
	asked  int
}

func (s *site) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	s.asked++
	w.WriteHeader(s.status)
	if _, err := w.Write([]byte(s.text)); err != nil {
		panic(err)
	}
}

// TestPath covers step 1 of "Part 2: the generator's stages" in the design: "The
// generator reads inputs.lock and stops when a file's hash differs."
func TestPath(t *testing.T) {
	t.Parallel()

	const wanted = "the file of the list"
	cases := []struct {
		name string

		// there is the content of the file in the folder, or empty for no file.
		there string

		site site

		// left is what the folder holds after the call, or empty for no file.
		left string

		// asked is how many requests the site got.
		asked int

		good, other bool
	}{
		{name: "InTheFolder", there: wanted, site: site{status: http.StatusOK, text: "not asked for"}, left: wanted, good: true},
		{name: "FetchedAndGood", site: site{status: http.StatusOK, text: wanted}, left: wanted, asked: 1, good: true},
		{name: "AnotherFileInTheFolder", there: "changed", site: site{status: http.StatusOK, text: wanted}, left: "changed", other: true},
		{name: "AnotherFileUpstream", site: site{status: http.StatusOK, text: "newer"}, asked: 1, other: true},
		{name: "NotFoundUpstream", site: site{status: http.StatusNotFound, text: wanted}, asked: 1},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewTLSServer(&one.site)
			t.Cleanup(server.Close)
			folder := lock.Folder{Dir: filepath.Join(t.TempDir(), "inputs"), Client: server.Client()}
			input := lock.Input{Name: "models/a.json", Source: server.URL + "/a.json", Fetched: "2026-12-03", Sha256: sum(wanted)}
			path := filepath.Join(folder.Dir, "models", "a.json")
			if one.there != "" {
				put(t, path, one.there)
			}

			got, err := folder.Path(context.Background(), input)
			if one.good && (err != nil || got != path) {
				t.Errorf("Path gave %q and the error %v, want %q", got, err, path)
			}
			if !one.good && (err == nil || errors.Is(err, lock.ErrOtherFile) != one.other) {
				t.Errorf("Path gave the error %v, want one that is lock.ErrOtherFile: %t", err, one.other)
			}
			if one.site.asked != one.asked {
				t.Errorf("the site got %d requests, want %d", one.site.asked, one.asked)
			}
			if left := files(t, folder.Dir); len(left) != min(1, len(one.left)) || left[path] != one.left {
				t.Errorf("the folder holds %q, want %q at %s and nothing else", left, one.left, path)
			}
		})
	}
}

// put writes a file and makes its folder.
func put(t *testing.T, path, text string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("make a folder: %v", err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatalf("write a file: %v", err)
	}
}

// files returns the content of every file below dir, by its path.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()

	found := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		text, err := os.ReadFile(path) //nolint:gosec // a file of this test's own folder
		found[path] = string(text)
		return err
	})
	if err != nil {
		t.Fatalf("read the folder: %v", err)
	}
	return found
}

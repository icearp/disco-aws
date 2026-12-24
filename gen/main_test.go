package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/icearp/disco-aws/gen/lock"
)

// TestRun covers step 1 of "Part 2: the generator's stages" in the design: a run stops
// when an input is not the file that the list names, and when there is no list.
func TestRun(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string

		// content is what the input's file holds. The list has the SHA-256 of "good".
		content string

		// list is the text of the list, or empty for a good one. noList is for no list.
		list   string
		noList bool

		want error
	}{
		{name: "TheFileOfTheList", content: "good"},
		{name: "AnotherFile", content: "bad", want: lock.ErrOtherFile},
		{name: "AListThatCannotBeUsed", content: "good", list: "[]", want: lock.ErrBadLock},
		{name: "NoList", content: "good", noList: true, want: fs.ErrNotExist},
	}
	for _, one := range cases {
		t.Run(one.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			write(t, filepath.Join(dir, "a.json"), one.content)
			list := filepath.Join(dir, "inputs.lock")
			if !one.noList {
				write(t, list, cmp.Or(one.list, goodList(t)))
			}
			var out strings.Builder
			err := run(t.Context(), list, lock.Folder{Dir: dir}, &out)
			if !errors.Is(err, one.want) {
				t.Errorf("run gave the error %v, want %v", err, one.want)
			}
			if said := out.String() != ""; said != (one.want == nil) {
				t.Errorf("run wrote %q, want a line only where every input is the file of the list", out.String())
			}
		})
	}
}

// goodList returns a list that names one input, a.json, with the content "good".
func goodList(t *testing.T) string {
	t.Helper()

	sum := sha256.Sum256([]byte("good"))
	text, err := json.Marshal([]lock.Input{{
		Name: "a.json", Source: "https://example.com/a.json", Fetched: "2026-12-03", Sha256: hex.EncodeToString(sum[:]),
	}})
	if err != nil {
		t.Fatalf("write the list: %v", err)
	}
	return string(text)
}

// write writes a file.
func write(t *testing.T, path, text string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatalf("write a file: %v", err)
	}
}

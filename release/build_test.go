package main

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"debug/elf"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// TestFill covers what `make release` makes, in an environment that would change the executable:
// disco's design has a release compared with a build on another machine. It runs alone, because it
// sets the environment and the working directory.
func TestFill(t *testing.T) {
	t.Setenv("GOAMD64", "v3")
	t.Setenv("GOFIPS140", "latest")
	t.Setenv("GOEXPERIMENT", "norandomizedheapbase64")
	t.Setenv("GOFLAGS", "-tags=other")
	t.Chdir("..")

	folder := t.TempDir()
	if err := fill(t.Context(), folder, "1.2.3"); err != nil {
		t.Fatalf("fill gave the error %v", err)
	}
	built, err := buildinfo.ReadFile(filepath.Join(folder, "disco-aws"))
	if err != nil {
		t.Fatal(err)
	}
	settings := map[string]string{}
	for _, setting := range built.Settings {
		settings[setting.Key] = setting.Value
	}
	want := map[string]string{
		"-buildmode": "exe", "-compiler": "gc", "-trimpath": "true", "CGO_ENABLED": "0", "GOARCH": "amd64", "GOOS": "linux", "GOAMD64": "v1",
	}
	if program, err := elf.Open(filepath.Join(folder, "disco-aws")); err != nil {
		t.Error(err)
	} else if program.Section(".symtab") != nil || program.Section(".debug_info") != nil {
		t.Error("the executable has the symbols that only a debugger reads")
	}
	if !maps.Equal(settings, want) || built.Path != pluginPackage {
		t.Errorf("%s was built with %q, want %q", built.Path, settings, want)
	}

	contents := unpacked(t, read(t, filepath.Join(folder, "disco-aws_linux_amd64.tar.gz")))
	if names := slices.Sorted(maps.Keys(contents)); !slices.Equal(names, []string{"LICENSE", "NOTICES", "disco-aws"}) {
		t.Fatalf("the archive holds %q", names)
	}
	if !bytes.Equal([]byte(contents["LICENSE"]), read(t, "LICENSE")) {
		t.Error("LICENSE is not that of the plugin")
	}
	// The AWS SDK has a copy of Go's singleflight with Go's licence, and Go's own source has code
	// of others, which names them.
	for _, want := range []string{
		"\n== the Go standard library, LICENSE\n", "\n== the Go standard library, PATENTS\n",
		"\n== github.com/aws/smithy-go@", ", NOTICE\n", ", internal/sync/singleflight/LICENSE\n", "\n== github.com/icearp/disco/plugin@",
		"runtime/memmove_amd64.s\n", "Vita Nuova Holdings", "Stephen L. Moshier", "fiat-crypto authors",
	} {
		if !strings.Contains(contents["NOTICES"], want) {
			t.Errorf("the notices lack %q", want)
		}
	}
	if strings.Contains(contents["NOTICES"], "\n== "+pluginPackage+"@") {
		t.Error("the notices name the plugin itself")
	}
}

// Neither Go's variables, nor its own settings file, nor a go.work beside go.mod counts.
func TestGoCommandReadsNoSettings(t *testing.T) {
	settings := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", settings)
	t.Setenv("GOTOOLCHAIN", "local")
	folder := t.TempDir()
	write(t, filepath.Join(settings, "go"), "env", "GOFLAGS=-tags=other\n")
	write(t, folder, "go.mod", "module other\n\ngo 1.27.0\n")
	write(t, folder, "go.work", "go 1.27.0\n\nuse .\n")
	got, err := goCommand(t.Context(), folder, plugin{OS: "linux", Arch: "amd64"}, "env", "GOFLAGS", "GOWORK", "GOTOOLCHAIN")
	if want := "\noff\n" + runtime.Version() + "\n"; err != nil || string(got) != want {
		t.Errorf("the settings are %q with the error %v, want %q", got, err, want)
	}
}

// write writes a file into a folder, which it makes where it is not there.
func write(t *testing.T, folder, name, content string) {
	t.Helper()

	if err := errors.Join(os.MkdirAll(folder, 0o700), os.WriteFile(filepath.Join(folder, name), []byte(content), 0o600)); err != nil {
		t.Fatal(err)
	}
}

// repository makes a checkout with one commit, which has the files by name.
func repository(t *testing.T, files map[string]string) string {
	t.Helper()

	folder := t.TempDir()
	for name, content := range files {
		write(t, filepath.Dir(filepath.Join(folder, name)), filepath.Base(name), content)
	}
	for _, args := range [][]string{
		{"init", "--quiet"},
		{"add", "--all"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "--message=one"},
	} {
		if _, err := git(t.Context(), folder, args...); err != nil {
			t.Fatal(err)
		}
	}
	return folder
}

func TestCheckClean(t *testing.T) {
	t.Parallel()

	checkout := repository(t, map[string]string{".gitignore": "/dist\n"})
	write(t, checkout, "dist", "")
	if err := checkClean(t.Context(), checkout); err != nil {
		t.Errorf("a clean checkout gave the error %v", err)
	}
	write(t, checkout, "new.go", "")
	if err := checkClean(t.Context(), checkout); !errors.Is(err, errDirty) {
		t.Errorf("a new file gave the error %v, want errDirty", err)
	}
	if err := os.Remove(filepath.Join(checkout, "new.go")); err != nil {
		t.Fatal(err)
	}
	write(t, checkout, ".gitignore", "other")
	if err := checkClean(t.Context(), checkout); !errors.Is(err, errDirty) {
		t.Errorf("a changed file gave the error %v, want errDirty", err)
	}
	if err := checkClean(t.Context(), t.TempDir()); err == nil {
		t.Error("a folder that is no checkout passed as a clean one")
	}
}

// Git says nothing of the changes here, and Go would compile each of them.
func TestCloneHasTheCommitAlone(t *testing.T) {
	checkout := repository(t, map[string]string{"main.go": "package main\n"})
	write(t, checkout, "ignored.go", "package main\n")
	write(t, filepath.Join(checkout, ".git", "info"), "exclude", "ignored.go\n")
	for _, args := range [][]string{{"update-index", "--assume-unchanged", "main.go"}, {"config", "core.autocrlf", "true"}} {
		if _, err := git(t.Context(), checkout, args...); err != nil {
			t.Fatal(err)
		}
	}
	write(t, checkout, "main.go", "package other\n")
	settings := t.TempDir()
	write(t, settings, "config", "[core]\n\tautocrlf = true\n")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(settings, "config"))
	write(t, filepath.Join(settings, "git"), "attributes", "* text eol=crlf\n")
	t.Setenv("XDG_CONFIG_HOME", settings)
	t.Setenv("GIT_DIR", filepath.Join(repository(t, map[string]string{"another": ""}), ".git"))

	if err := checkClean(t.Context(), checkout); err != nil {
		t.Fatalf("the changes are not hidden from Git: %v", err)
	}
	source := t.TempDir()
	if err := clone(t.Context(), checkout, source); err != nil {
		t.Fatalf("clone gave the error %v", err)
	}
	if err := os.RemoveAll(filepath.Join(source, ".git")); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(source)
	if err != nil {
		t.Fatal(err)
	}
	if content := read(t, filepath.Join(source, "main.go")); len(files) != 1 || string(content) != "package main\n" {
		t.Errorf("the clone has %v, and main.go is %q", files, content)
	}
}

// A module that was changed in Go's cache ends the build.
func TestAChangedModule(t *testing.T) {
	cache, source := t.TempDir(), t.TempDir()
	const module = "github.com/icearp/disco/plugin"
	of := plugin{Key: "zoo", OS: "linux", Arch: "amd64"}
	version, err := goCommand(t.Context(), "..", of, "list", "-m", "-f", "{{.Version}}", module)
	if err != nil {
		t.Fatal(err)
	}
	used := strings.TrimSpace(string(version))
	write(t, source, "go.mod", "module other\n\ngo 1.27.0\n\nrequire "+module+" "+used+"\n")
	write(t, source, "go.sum", string(read(t, filepath.Join("..", "go.sum"))))
	shared, err := goCommand(t.Context(), source, of, "env", "GOMODCACHE")
	if err != nil {
		t.Fatal(err)
	}
	// The other cache gets the module from the files of the machine's own, without the network.
	t.Setenv("GOPROXY", "file://"+filepath.Join(strings.TrimSpace(string(shared)), "cache", "download"))
	t.Setenv("GOMODCACHE", cache)
	t.Cleanup(func() {
		if _, err = exec.CommandContext(context.WithoutCancel(t.Context()), "go", "clean", "-modcache").Output(); err != nil {
			t.Errorf("empty the cache: %v", err)
		}
	})
	if _, err = goCommand(t.Context(), source, of, "mod", "download", module); err != nil {
		t.Fatal(err)
	}
	if _, err = goCommand(t.Context(), source, of, "mod", "verify"); err != nil {
		t.Fatalf("the module is refused before it is changed: %v", err)
	}
	folder := filepath.Join(cache, "github.com", "icearp", "disco", "plugin@"+used)
	if err = os.Chmod(folder, 0o700); err != nil { //nolint:gosec // it is a folder
		t.Fatal(err)
	}
	write(t, folder, "added.go", "package plugin\n")
	if err = build(t.Context(), source, t.TempDir(), of); err == nil || !strings.Contains(err.Error(), "go mod") {
		t.Errorf("build gave the error %v, want that of go mod verify", err)
	}
}

// The clone's copy of the program makes the release. Here that is a program that says which files
// it was built from, and that fails where the commit tells it to.
func TestRunUsesTheClone(t *testing.T) {
	const program = `package main

import (
	"os"
	"path/filepath"
	"strings"
)

func main() {
	if _, err := os.Stat("fail"); err == nil {
		os.Exit(1)
	}
	files, _ := filepath.Glob("release/*")
	made := os.Args[1] + " " + os.Getenv("RELEASE_VERSION") + " " + strings.Join(files, " ")
	if err := os.WriteFile(filepath.Join(os.Args[2], "SHA256SUMS"), []byte(made), 0o600); err != nil {
		panic(err)
	}
}
`
	files := map[string]string{
		".gitignore": "/dist*\nignored.go\n", "go.mod": "module other\n\ngo 1.27.0\n\ntoolchain " + runtime.Version() + "\n",
		"release/main.go": program,
	}
	checkout := func() string {
		folder := repository(t, files)
		write(t, filepath.Join(folder, "release"), "ignored.go", "package main\n\nfunc init() { panic(\"ignored\") }\n")
		return folder
	}
	temporary := t.TempDir()
	good := checkout()
	files["fail"] = ""
	bad := checkout()
	t.Setenv("TMPDIR", temporary)
	t.Setenv("RELEASE_VERSION", "1.2.3")

	t.Chdir(good)
	var printed bytes.Buffer
	if err := run(t.Context(), "1.2.3", &printed); err != nil || printed.String() != "fill 1.2.3 release/main.go" {
		t.Errorf("run printed %q and gave the error %v", printed.String(), err)
	}
	t.Chdir(bad)
	printed.Reset()
	if err := run(t.Context(), "1.2.3", &printed); err == nil || printed.Len() > 0 {
		t.Errorf("where the program fails, run printed %q and gave the error %v", printed.String(), err)
	}
	if made, err := filepath.Glob("dist*"); err != nil || len(made) != 0 {
		t.Errorf("a failed release left %q, and the error %v", made, err)
	}
	if left, err := os.ReadDir(temporary); err != nil || len(left) != 0 {
		t.Errorf("run left the temporary files %v, and the error %v", left, err)
	}
}

// What can be refused is refused before anything is built or made.
func TestRunRefuses(t *testing.T) {
	t.Chdir(repository(t, map[string]string{".gitignore": "/dist\n", "go.mod": "module other\n\ngo 1.27.0\n\ntoolchain go1.27.0\n"}))
	refused := func(what, version string, want error) {
		t.Helper()
		var printed bytes.Buffer
		if err := run(t.Context(), version, &printed); !errors.Is(err, want) || printed.Len() > 0 {
			t.Errorf("%s: run printed %q and gave the error %v, want %v", what, printed.String(), err, want)
		}
	}
	for _, version := range []string{"", "v1.2.3", `1.2.3"; touch made; echo "`} {
		refused("the version "+version, version, errVersion)
	}
	refused("another Go", "1.2.3", errOtherGo)
	write(t, ".", "new", "")
	refused("a changed checkout", "1.2.3", errDirty)
	write(t, "dist", "SHA256SUMS", "old")
	refused("a folder that is there", "1.2.3", errThere)
}

// A folder that has the name of a finished release is a finished one.
func TestFinish(t *testing.T) {
	t.Chdir(t.TempDir())
	failed := errors.New("it failed")
	if err := finish(func(string) error { return failed }); !errors.Is(err, failed) {
		t.Errorf("finish gave the error %v, want %v", err, failed)
	}
	if left, err := os.ReadDir("."); err != nil || len(left) != 0 {
		t.Errorf("a failed release left %v, and the error %v", left, err)
	}
	if err := finish(func(unfinished string) error {
		if _, err := os.Stat("dist"); !errors.Is(err, os.ErrNotExist) {
			t.Error("the folder has its name before it is filled")
		}
		return os.WriteFile(filepath.Join(unfinished, "a"), nil, 0o600)
	}); err != nil {
		t.Errorf("finish gave the error %v", err)
	}
	if _, err := os.Stat(filepath.Join("dist", "a")); err != nil {
		t.Errorf("the folder lacks its file: %v", err)
	}
}

func TestNoticesIn(t *testing.T) {
	t.Parallel()

	const theirs = "// Copyright 1984 by Someone\n// Permission is granted."
	source := "// Copyright 2009 The Go Authors. All rights reserved.\n\npackage a\n\n" + theirs + "\n\n// The above copyright notice is a phrase.\nvar a int\n\n/* Copyright (c) 1999 Another */\n"
	if got, want := noticesIn(source), []string{theirs, "/* Copyright (c) 1999 Another */"}; !slices.Equal(got, want) {
		t.Errorf("noticesIn gave %q, want %q", got, want)
	}
}

// A notice counts in each kind of file that Go builds, and only a module without one is refused.
func TestTextsOfAPackage(t *testing.T) {
	t.Parallel()

	folder := t.TempDir()
	write(t, folder, "LICENSE", "a licence")
	const notice = "// Copyright 1984 by Someone"
	one := linked{ImportPath: "example.com/a", Dir: folder, Module: &module{Path: "example.com/a", Version: "v1.0.0", Dir: folder}}
	one.GoFiles, one.SFiles, one.HFiles = []string{"a.go", "b.go"}, []string{"a.s"}, []string{"a.h"}
	for _, name := range []string{"a.go", "a.s", "a.h"} {
		write(t, folder, name, notice+"\n")
	}
	write(t, folder, "b.go", "package a\n")
	texts := map[string]string{}
	if err := one.addTo(texts); err != nil {
		t.Fatalf("addTo gave the error %v", err)
	}
	const in = "example.com/a@v1.0.0, in example.com/a/"
	if want := map[string]string{"example.com/a@v1.0.0, LICENSE": "a licence", in + "a.go": notice, in + "a.s": notice, in + "a.h": notice}; !maps.Equal(texts, want) {
		t.Errorf("the texts are %q, want %q", texts, want)
	}
}

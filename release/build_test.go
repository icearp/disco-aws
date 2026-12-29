package main

import (
	"bytes"
	"debug/buildinfo"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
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
	// of others: for the last three the licence asks for the notice in all copies.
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

// Neither Go's own settings file nor a go.work beside go.mod counts.
func TestGoCommandReadsNoSettings(t *testing.T) {
	settings := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", settings)
	t.Chdir(t.TempDir())
	for path, content := range map[string]string{
		filepath.Join(settings, "go", "env"): "GOFLAGS=-tags=other\n", "go.mod": "module other\n\ngo 1.27.0\n", "go.work": "go 1.27.0\n\nuse .\n",
	} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := goCommand(t.Context(), plugin{OS: "linux", Arch: "amd64"}, "env", "GOFLAGS", "GOWORK")
	if want := "\noff\n"; err != nil || string(got) != want {
		t.Errorf("the settings are %q with the error %v, want %q", got, err, want)
	}
}

// repository makes a checkout with one commit.
func repository(t *testing.T) string {
	t.Helper()

	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, ".gitignore"), []byte("/dist\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "one"},
	} {
		if output, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", folder}, args...)...).CombinedOutput(); err != nil { //nolint:gosec // the arguments are above
			t.Fatalf("git %q: %v\n%s", args, err, output)
		}
	}
	return folder
}

func TestCheckClean(t *testing.T) {
	t.Parallel()

	checkout := repository(t)
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(checkout, name), []byte("other"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("dist")
	if err := checkClean(t.Context(), checkout); err != nil {
		t.Errorf("a clean checkout gave the error %v", err)
	}
	write("new.go")
	if err := checkClean(t.Context(), checkout); !errors.Is(err, errDirty) {
		t.Errorf("a new file gave the error %v, want errDirty", err)
	}
	if err := os.Remove(filepath.Join(checkout, "new.go")); err != nil {
		t.Fatal(err)
	}
	write(".gitignore")
	if err := checkClean(t.Context(), checkout); !errors.Is(err, errDirty) {
		t.Errorf("a changed file gave the error %v, want errDirty", err)
	}
	if err := checkClean(t.Context(), t.TempDir()); err == nil {
		t.Error("a folder that is no checkout passed as a clean one")
	}
}

// What can be refused is refused before anything is built or made.
func TestRunRefuses(t *testing.T) {
	t.Chdir(repository(t))
	for _, version := range []string{"", "v1.2.3", `1.2.3"; touch made; echo "`} {
		if err := run(t.Context(), "dist", version); !errors.Is(err, errVersion) {
			t.Errorf("the version %q gave the error %v, want errVersion", version, err)
		}
	}
	if err := os.Mkdir("dist", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), "dist", "1.2.3"); !errors.Is(err, errThere) {
		t.Errorf("a folder that is there gave the error %v, want errThere", err)
	}
	if err := os.WriteFile("new", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), "other", "1.2.3"); !errors.Is(err, errDirty) {
		t.Errorf("a changed checkout gave the error %v, want errDirty", err)
	}
	if err := os.Remove("new"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("go.mod", []byte("module other\n\ngo 1.27.0\n\ntoolchain go1.27.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkGo(t.Context()); !errors.Is(err, errOtherGo) {
		t.Errorf("another Go gave the error %v, want errOtherGo", err)
	}
}

// A folder that has the name of a finished release is a finished one.
func TestFinish(t *testing.T) {
	t.Chdir(t.TempDir())
	failed := errors.New("it failed")
	if err := finish("dist", func(string) error { return failed }); !errors.Is(err, failed) {
		t.Errorf("finish gave the error %v, want %v", err, failed)
	}
	if left, err := os.ReadDir("."); err != nil || len(left) != 0 {
		t.Errorf("a failed release left %v, and the error %v", left, err)
	}
	if err := finish("dist", func(unfinished string) error {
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

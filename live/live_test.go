//go:build sandbox

// Package live_test runs disco and this plugin against a real AWS account, which it changes. The
// Makefile, at its target `sandbox`, says what it needs.
package live_test

import (
	"archive/zip"
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	region = "us-west-2"

	// settles is how long AWS is given before a change is seen everywhere. It is a length of time
	// because there is no state to wait for: IAM answers a call from any of its copies, so one
	// answer with the change does not say that the next has it.
	settles = 15 * time.Second
)

// account is the real account, with what the test made in it.
type account struct {
	t       *testing.T
	folder  string
	profile string
	bucket  string

	// made holds, for each thing the test made, the call that deletes it.
	made [][]string
}

// aws makes one call with the AWS CLI and returns what it prints.
func (a *account) aws(arguments ...string) string {
	a.t.Helper()

	out, err := a.call(arguments...)
	if err != nil {
		a.t.Fatalf("aws %s %s: %v", arguments[0], arguments[1], err)
	}
	return out
}

func (a *account) call(arguments ...string) (string, error) {
	arguments = append(slices.Clone(arguments), "--profile", a.profile, "--region", region, "--output", "text")
	// The calls that clean up come after the end of the test's context.
	ctx := context.WithoutCancel(a.t.Context())
	out, err := exec.CommandContext(ctx, "aws", arguments...).Output() //nolint:gosec // the arguments are the test's own
	if failed, is := errors.AsType[*exec.ExitError](err); is {
		err = errors.New(strings.TrimSpace(string(failed.Stderr)))
	}
	return strings.TrimSpace(string(out)), err
}

// undo notes the call that deletes what was just made.
func (a *account) undo(arguments ...string) { a.made = append(a.made, arguments) }

// clean deletes what the test made, the last thing first.
func (a *account) clean() {
	a.t.Helper()

	for _, call := range slices.Backward(a.made) {
		if _, err := a.call(call...); err != nil {
			a.t.Errorf("this is left in the account, and has to be deleted by hand: aws %s: %v", strings.Join(call, " "), err)
		}
	}
	a.made = nil
}

// file writes a file for a call to read, and returns how the AWS CLI names it.
func (a *account) file(name string, content []byte) string {
	a.t.Helper()

	path := filepath.Join(a.folder, name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		a.t.Fatal(err)
	}
	return "file://" + path
}

// zipped returns an archive with one small file.
func (a *account) zipped(name string) string {
	a.t.Helper()

	var archive bytes.Buffer
	to := zip.NewWriter(&archive)
	inside, err := to.Create(name)
	if err == nil {
		_, err = inside.Write([]byte("made = True\n"))
	}
	if err = errors.Join(err, to.Close()); err != nil {
		a.t.Fatal(err)
	}
	return strings.Replace(a.file(name+".zip", archive.Bytes()), "file:", "fileb:", 1)
}

// disco runs the program and returns what it prints.
func (a *account) disco(arguments ...string) string {
	a.t.Helper()

	command := exec.CommandContext(a.t.Context(), os.Getenv("DISCO"), append(arguments, "--db", filepath.Join(a.folder, "live.db"))...) //nolint:gosec // it is the program under test
	// Without the file of long-lived keys, the scan signs in as the person who runs the test does.
	command.Env = append(os.Environ(), "XDG_DATA_HOME="+a.folder, "AWS_SHARED_CREDENTIALS_FILE=/dev/null", "DISCO_ALLOW_UNVERIFIED_PLUGINS=true")
	var said bytes.Buffer
	command.Stderr = &said
	out, err := command.Output()
	if err != nil {
		a.t.Fatalf("disco %s: %v\n%s", strings.Join(arguments[:2], " "), err, said.String())
	}
	return string(out)
}

// rows runs a command of disco that lists something, and reads the list into rows.
func (a *account) rows(into any, arguments ...string) {
	a.t.Helper()

	if err := json.Unmarshal([]byte(a.disco(append(arguments, "--output", "json")...)), into); err != nil {
		a.t.Fatalf("read the list of disco %s: %v", strings.Join(arguments[:2], " "), err)
	}
}

// scan scans the account under the printed policy. Each unit has to be complete.
func (a *account) scan(number string) {
	a.t.Helper()

	<-time.After(settles)
	scan := []string{"scan", "start", "aws", "--profile", os.Getenv("DISCO_LIVE_SCAN_PROFILE"), "--region", region, "--quiet"}
	for _, service := range []string{"AWS Identity and Access Management", "Amazon Elastic Compute Cloud", "Amazon Simple Storage Service", "AWS Lambda"} {
		scan = append(scan, "--service", service)
	}
	a.disco(scan...)
	var units []struct{ CollectorId, Outcome, Error string }
	a.rows(&units, "scan", "units", number)
	if len(units) == 0 {
		a.t.Errorf("scan %s has no unit", number)
	}
	for _, unit := range units {
		if unit.Outcome != "Complete" {
			a.t.Errorf("the unit %s of scan %s ended %s: %s", unit.CollectorId, number, unit.Outcome, unit.Error)
		}
	}
}

// changes returns what the scans after one logged: for each change its type, the resource's type
// and name, and the paths of the diff, each once.
func (a *account) changes(since string) []string {
	a.t.Helper()

	var rows []struct {
		ChangeType, ResourceType, ResourceName string
		Diff                                   []struct{ Path string }
	}
	a.rows(&rows, "change", "list", "--since", since)
	var changes []string
	for _, row := range rows {
		change := []string{row.ChangeType, row.ResourceType, strings.Replace(row.ResourceName, a.bucket, "disco-live-bucket", 1)}
		for _, one := range row.Diff {
			change = append(change, one.Path)
		}
		changes = append(changes, strings.Join(slices.Compact(change), " "))
	}
	slices.Sort(changes)
	return changes
}

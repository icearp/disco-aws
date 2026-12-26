package lock

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
)

// ErrOtherFile is the error of a file whose SHA-256 is not the one that the list has.
var ErrOtherFile = errors.New("the file is not the one that the list of inputs names")

// Folder is a folder that holds the inputs. It fetches a file that it does not have.
type Folder struct {
	// Dir is the folder's path. It is made when the first file is fetched.
	Dir string

	// Client fetches the files.
	Client *http.Client
}

// Path returns the path of an input's file, whose content has the SHA-256 of the list.
//
// A file that the folder does not have is fetched first. Path gives [ErrOtherFile] for a
// file with another content. It then leaves a file that was in the folder as it was, and
// keeps nothing of one that it fetched.
func (f Folder) Path(ctx context.Context, input Input) (string, error) {
	path := filepath.Join(f.Dir, filepath.FromSlash(input.Name))
	found, err := sumOf(path)
	if errors.Is(err, fs.ErrNotExist) {
		return path, f.fetch(ctx, input, path)
	}
	if err != nil {
		return "", err
	}
	if found == input.Sha256 {
		return path, nil
	}
	err = fmt.Errorf("%w: %s has the SHA-256 %s, and the list has %s", ErrOtherFile, path, found, input.Sha256)
	if input.Fetched != "" {
		return "", fmt.Errorf("%w. Put the file that was fetched on %s there. Keep the one that is there: "+
			"AWS may not publish it any more", err, input.Fetched)
	}
	return "", fmt.Errorf("%w. Remove that file, and the next run fetches the one of %s %s", err, input.Module, input.Version)
}

// sumOf returns the SHA-256 of the file at path.
func sumOf(path string) (string, error) {
	file, err := os.Open(path) //nolint:gosec // a path below the folder of inputs
	if err != nil {
		return "", fmt.Errorf("open an input: %w", err)
	}
	hash := sha256.New()
	_, err = io.Copy(hash, file)
	if err = errors.Join(err, file.Close()); err != nil {
		return "", fmt.Errorf("read the input %s: %w", path, err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// fetch gets an input from its Source and puts it at path, if it is the file of the list.
func (f Folder) fetch(ctx context.Context, input Input, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("make the folder of an input: %w", err)
	}
	part, err := os.CreateTemp(filepath.Dir(path), ".fetch-*")
	if err != nil {
		return fmt.Errorf("make a file for an input: %w", err)
	}
	found, err := f.download(ctx, input.Source, part)
	err = errors.Join(err, part.Close())
	if err == nil && found != input.Sha256 {
		err = otherUpstream(input, found)
	}
	if err == nil {
		err = os.Rename(part.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("fetch the input %s: %w", input.Name, errors.Join(err, os.Remove(part.Name())))
	}
	return nil
}

// otherUpstream returns the error of a file that was fetched and is not the one of the
// list. A file with no version upstream changes there with time, and its older form
// cannot be fetched.
func otherUpstream(input Input, found string) error {
	err := fmt.Errorf("%w: the file at %s has the SHA-256 %s, and the list has %s", ErrOtherFile, input.Source, found, input.Sha256)
	if input.Fetched == "" {
		return err
	}
	return fmt.Errorf("%w. AWS publishes the newest form of this file only, and it has changed since %s. "+
		"Copy the file of that day into the folder of inputs. Or, to use today's file, download it from there into that "+
		"folder, and give the entry its SHA-256 and today as the day it was Fetched", err, input.Fetched)
}

// download writes what is at url to into, and returns its SHA-256.
func (f Folder) download(ctx context.Context, url string, into io.Writer) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("ask for %s: %w", url, err)
	}
	answer, err := f.Client.Do(request)
	if err != nil {
		return "", fmt.Errorf("ask for %s: %w", url, err)
	}
	hash := sha256.New()
	if answer.StatusCode == http.StatusOK {
		_, err = io.Copy(io.MultiWriter(into, hash), answer.Body)
	} else {
		err = fmt.Errorf("the answer has the status %s", answer.Status)
	}
	if err = errors.Join(err, answer.Body.Close()); err != nil {
		return "", fmt.Errorf("read %s: %w", url, err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

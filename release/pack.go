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
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// errVersion is the error for a version that disco would refuse.
var errVersion = errors.New("the version is not of the form MAJOR.MINOR.PATCH, such as 1.2.3")

// plugin is what a release says of the plugin.
type plugin struct{ Key, ContractVersion, Version, OS, Arch string }

// file is a file of the archive beside the executable.
type file struct {
	Name    string
	Content []byte
}

// manifest is manifest.json. The design of disco has its fields, under Plugin verification.
type manifest struct {
	Name            string    `json:"Name"`
	Version         string    `json:"Version"`
	ContractVersion string    `json:"ContractVersion"`
	Archives        []archive `json:"Archives"`
}

type archive struct {
	OS               string `json:"OS"` //nolint:tagliatelle // disco reads the field by this name
	Arch             string `json:"Arch"`
	FileName         string `json:"FileName"`
	SHA256           string `json:"SHA256"`           //nolint:tagliatelle // as above
	ExecutableSHA256 string `json:"ExecutableSHA256"` //nolint:tagliatelle // as above
}

func checkVersion(version string) error {
	number := `(0|[1-9][0-9]*)`
	if !regexp.MustCompile(`\A` + number + `\.` + number + `\.` + number + `\z`).MatchString(version) {
		return fmt.Errorf("%w: %q", errVersion, version)
	}
	return nil
}

// pack writes the archive, manifest.json and SHA256SUMS beside the executable, which is disco-<key> in the
// folder.
func pack(folder string, of plugin, others []file) error {
	name := "disco-" + of.Key
	executable, err := os.ReadFile(filepath.Join(folder, name)) //nolint:gosec // the caller names the folder
	if err != nil {
		return fmt.Errorf("read the executable; build it first: %w", err)
	}
	packed, err := archived(append([]file{{Name: name, Content: executable}}, others...))
	if err != nil {
		return err
	}
	fileName := name + "_" + of.OS + "_" + of.Arch + ".tar.gz"
	text, err := json.MarshalIndent(manifest{
		Name: of.Key, Version: of.Version, ContractVersion: of.ContractVersion,
		Archives: []archive{{OS: of.OS, Arch: of.Arch, FileName: fileName, SHA256: sha256Of(packed), ExecutableSHA256: sha256Of(executable)}},
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("write the manifest: %w", err)
	}
	text = append(text, '\n')
	// In the form that sha256sum --check reads.
	sums := fmt.Sprintf("%s  %s\n%s  %s\n%s  manifest.json\n", sha256Of(executable), name, sha256Of(packed), fileName, sha256Of(text))
	for path, content := range map[string][]byte{fileName: packed, "manifest.json": text, "SHA256SUMS": []byte(sums)} {
		if err = os.WriteFile(filepath.Join(folder, path), content, 0o600); err != nil { //nolint:gosec // the caller names the folder
			return fmt.Errorf("write %s: %w", path, err)
		}
	}
	return nil
}

// archived returns a gzip-compressed tar file of the files. The first is the executable. It holds
// no time, no user and no group, which would differ between two machines.
func archived(files []file) ([]byte, error) {
	var packed bytes.Buffer
	zipped, err := gzip.NewWriterLevel(&packed, gzip.BestCompression)
	if err != nil {
		return nil, fmt.Errorf("compress the archive: %w", err)
	}
	entries := tar.NewWriter(zipped)
	mode := int64(0o755)
	for _, one := range files {
		header := &tar.Header{Typeflag: tar.TypeReg, Name: one.Name, Size: int64(len(one.Content)), Mode: mode, ModTime: time.Unix(0, 0), Format: tar.FormatUSTAR}
		if err = entries.WriteHeader(header); err != nil {
			return nil, fmt.Errorf("pack %s: %w", one.Name, err)
		}
		if _, err = entries.Write(one.Content); err != nil {
			return nil, fmt.Errorf("pack %s: %w", one.Name, err)
		}
		mode = 0o644
	}
	if err = errors.Join(entries.Close(), zipped.Close()); err != nil {
		return nil, fmt.Errorf("end the archive: %w", err)
	}
	return packed.Bytes(), nil
}

func sha256Of(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

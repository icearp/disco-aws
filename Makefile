# The checks a change must pass. For a pull request and for main CI runs `make check`, and
# nothing else, so CI and a developer run the same commands. The Go patch release and the
# vulnerability database can still differ between the two.

# Pinned tools. CI reads the golangci-lint version from here.
GOLANGCI_LINT_VERSION := 2.16.0
GOVULNCHECK_VERSION := v1.11.0
GO_LICENSES_VERSION := v2.0.1

# The most bytes that the plugin's executable may have: 25817248, the first measured size of the six
# services with quotas, plus 10%. Digits only: `size` fails for anything else.
SIZE_BUDGET := 28398972

# The licences a dependency may carry, each by the name go-licenses gives it. That is
# the SPDX name, except BSD-0-Clause: SPDX calls that licence 0BSD.
# The design, under Threat model and release integrity, has the list. The
# project owner chose the tool, these three BSD names, and that tests are checked too.
# Ask before you change any of the three.
ALLOWED_LICENCES := MIT,BSD-0-Clause,BSD-2-Clause,BSD-3-Clause,ISC,Apache-2.0,MPL-2.0

# What every pull request must pass, and what a developer runs before a commit.
.PHONY: check
check: mod-check lint build size test vuln licences

# Changes nothing: fails when go.mod or go.sum is not tidy, or a downloaded module does
# not match go.sum.
.PHONY: mod-check
mod-check:
	go mod tidy -diff
	go mod verify

.PHONY: lint
lint: golangci-lint-is-pinned
	golangci-lint run ./...

.PHONY: build
build:
	go build ./...

# Fails when the plugin's executable is larger than its budget. The core's design, under Binary size,
# says why there is one. The build is for one system on every machine, because the size differs from
# one system to another.
.PHONY: size
size:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/disco-aws-linux-amd64 .
	@size=$$(wc -c < bin/disco-aws-linux-amd64) || exit 1; \
	echo "bin/disco-aws-linux-amd64 has $$size bytes, and the budget is $(SIZE_BUDGET)."; \
	if ! [ "$$size" -le "$(SIZE_BUDGET)" ]; then \
		echo "error: the plugin is larger than its budget, or SIZE_BUDGET is not a number in digits alone."; \
		echo "A new service adds its part of the SDK, and that is a reason to raise the budget on purpose."; \
		echo "Where no service was added, the linker may keep unused methods: look for a new import of text/template."; \
		exit 1; \
	fi

# Makes what a release has but for its signature, in dist/. The program in release/ says what that
# is. VERSION is the version without a v, as in `make release VERSION=1.2.3`. It reaches the program
# through the environment, as it was written, so that no shell and no make runs a part of it.
# The Go is the one of the `toolchain` line. The settings of Go that could change the program or
# keep it from running are cleared.
.PHONY: release
unexport VERSION
release: export RELEASE_VERSION = $(value VERSION)
release: export GOTOOLCHAIN := $(shell sed -n 's/^toolchain //p' go.mod)
release: export GOENV := off
release: export GOWORK := off
release: export GOFLAGS :=
release: export GOEXPERIMENT :=
release: export GOOS :=
release: export GOARCH :=
release: export GOAMD64 :=
release: export GOFIPS140 :=
release:
	go run ./release

# The race detector needs cgo and a C compiler.
.PHONY: test
test:
	CGO_ENABLED=1 go test -race -count=1 ./...

# What a developer runs beside `make check` when the generator, its hints or its inputs
# change: the committed plans are what the generator writes, and every hint is needed. It is
# no part of `make check`, because it needs AWS's files in gen/inputs/, and CI cannot get
# those that have no version at AWS.
.PHONY: generated
generated:
	go test -count=1 -tags=inputs ./gen

# Runs disco and this plugin against a real AWS account: it makes resources, scans, changes them
# and scans again. It scans every service, and makes resources in IAM, EC2, S3 and Lambda only. It
# takes a few minutes and deletes what it made. Everything it makes is named disco-live-*, but
# for the scanning role. It needs the AWS CLI and:
#   DISCO                    the disco program to run
#   DISCO_LIVE_PROFILE       the profile of an account for tests, with the right to make all that
#   DISCO_LIVE_SCAN_PROFILE  a profile that assumes DISCO_LIVE_SCAN_ROLE in that account
#   DISCO_LIVE_SCAN_ROLE     the name of the role to make for the scans. It must not exist yet
.PHONY: sandbox
sandbox:
	CGO_ENABLED=0 go build -trimpath -o bin/disco-aws .
	DISCO_LIVE_PLUGIN=$(CURDIR)/bin/disco-aws go test -count=1 -timeout=15m -tags=sandbox ./live

# `go run package@version` does not read this module's go.mod. Left alone it can build
# govulncheck with an older Go than the module requires, and govulncheck then refuses to
# load the module. GOTOOLCHAIN names the Go that the module itself is built with.
.PHONY: vuln
vuln:
	GOTOOLCHAIN=$$(go env GOVERSION) go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

# Fails when a package that disco's code or tests import, directly or through another
# package, has a licence outside the list, or none that the tool can name.
# Four gaps. It reads the build for this machine, so it does not see an import in a
# file that this build leaves out: another operating system or architecture, a build
# tag, cgo switched the other way. It reads one file for a package, the nearest in which
# it recognises a licence, so another licence file beside or above that one is not read.
# And with --include_tests it skips every package whose import path ends in `.test`.
# The fourth: it names a text by the licence that the text resembles, so a restriction
# that somebody added to a licence passes.
# --ignore leaves out this repository's own packages, and still checks what they import.
# GOTOOLCHAIN makes `go run` build the tool with the Go that the module is built with.
# Built with another Go, the tool does not know the standard library's packages and
# stops with an error.
.PHONY: licences
licences:
	GOTOOLCHAIN=$$(go env GOVERSION) go run github.com/google/go-licenses/v2@$(GO_LICENSES_VERSION) check ./... --include_tests --allowed_licenses=$(ALLOWED_LICENCES) --ignore github.com/icearp/disco-aws

.PHONY: golangci-lint-is-pinned
golangci-lint-is-pinned:
	@found=$$(golangci-lint version --short) || { \
		echo "error: golangci-lint is not installed or did not run."; \
		echo "Install version $(GOLANGCI_LINT_VERSION): https://golangci-lint.run/docs/welcome/install/"; \
		exit 1; \
	}; \
	if [ "$$found" != "$(GOLANGCI_LINT_VERSION)" ]; then \
		echo "error: golangci-lint is version $$found, and this repository pins $(GOLANGCI_LINT_VERSION)."; \
		echo "Another version can report different findings than CI does."; \
		echo "Install version $(GOLANGCI_LINT_VERSION): https://golangci-lint.run/docs/welcome/install/"; \
		exit 1; \
	fi

.PHONY: print-golangci-lint-version
print-golangci-lint-version:
	@echo $(GOLANGCI_LINT_VERSION)

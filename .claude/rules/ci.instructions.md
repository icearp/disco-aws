---
paths:
  - ".github/**"
  - "Makefile"
  - ".golangci.yml"
  - "**/go.mod"
---

# CI and tools

## One list of checks

- The checks are targets of the `Makefile`. CI runs `make check`, for a pull request and for
  a push to main, and decides nothing else. Add a check to the `Makefile`, never to the
  workflow alone: a check that exists only in CI cannot be run before a push.
- A check must be able to fail. Before you add one, run it on a deliberate mistake and
  see it fail, and say in the pull request what the mistake was.
- Never make a failing check pass by hiding it: no `|| true`, no `continue-on-error`,
  no check that is skipped on a condition, no output read through a pipe that drops the
  exit status.

## Pinned tools

- Every tool that `make check` runs has one pinned version, in the `Makefile`. Never run a tool at `@latest`.
- `golangci-lint` is installed as its release binary, in the version the `Makefile`
  pins. `make lint` stops when the installed version differs.
- `go.mod` carries a `toolchain` line. It names a patch release of Go, because Go has no
  way to ask for the newest one. Raise it in a pull request of its own when a newer patch
  release fixes a vulnerability.
- To move a pin, change the version in a pull request of its own, run `make check`, and
  list in the description any finding that appeared or went away.
- To add or drop a linter, or to change a limit, ask the project owner first. Every
  linter in `.golangci.yml` was chosen by the owner.

## Workflow files

- Pin every action to a full commit SHA, with the version in a comment beside it. A tag
  can be moved to other code; a SHA cannot. The design, under Threat model and release
  integrity, has the rule.
- Give the workflow `permissions: contents: read`. A job that needs more asks for it in
  its own `permissions:` block, with the reason in a comment.
- Never use the `pull_request_target` trigger. It runs with the repository's secrets on
  code from a pull request.
- Check out with `persist-credentials: false`.
- Pull-request CI uses no secret and no cloud credentials. Its tests run on made-up
  data. One exception is in the design and not built: reading the private store of the
  generator's inputs.
- Every job runs on a Ubicloud runner, and none on a runner that GitHub hosts. The project
  owner decided it for every job, those with cloud credentials included.
- Name the Ubuntu version in the label, as in `ubicloud-standard-2-ubuntu-2604`. Never
  use a label without one, such as `ubicloud-standard-2` or `ubuntu-latest`: it is an
  alias, and its owner can point it at a newer Ubuntu.
- Ubicloud bills runner time by the minute, and a larger runner costs more per minute.
  Ask the project owner before you add a job or a schedule, or change the runner.

## Speed

- The project owner wants pull-request CI as fast as reasonably possible. When you add or
  change a check, look for the faster way to the same proof. Never buy speed with proof:
  no short form of a test, and no check skipped to save time.
- Do not take `-count=1` or `-race` out of the `Makefile`. A cached test result is not a
  run.
- After every merge, wait for the run of main to end, and read its result before you merge
  anything else.
- The job's `timeout-minutes` guards against a hang. It is not a limit on speed.

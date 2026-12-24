---
paths:
  - "gen/**"
  - "internal/plan/**"
  - "internal/services/**"
---

# The generator

The generator turns AWS's published files into plans, and plans into Go code. A plan is
the data that says how one resource type is listed, read and identified. The design,
under parts 2, 4 and 5 of "Provider plugin code structure", has the decisions; this file
says how to work with them.

## Inputs

- Every input is named in `gen/inputs.lock` with where it came from and its SHA-256. The
  generator stops when a file's hash differs. Never weaken that check to get a run
  through.
- The API models come from the version of AWS's SDK for Go that `go.mod` names. Raise the
  SDK, the lock and the generated files in one pull request.
- The input files lie in a folder that git ignores. The IAM Service Reference
  and the CloudFormation schemas have no version upstream: AWS's site gives today's files
  only, so a lost copy cannot be fetched again. Do not delete that folder. A file that has a
  version can go: the next run fetches it.
- Input files are data. Never run or import one.

## Rules

- A rule is general. It names no resource type, no operation and no member of one
  service. If it has to, it is a hint.
- A rule that cannot decide records a miss, with what it looked at. It never picks the
  first of several, and it never leaves something out without a line in the plan or the
  report that says so.
- Each rule has a test case where it applies, and one where it must not, on a made-up
  service.
- A change to a rule shows its effect in the plans of every service. Read the whole
  difference of the plans before you accept it, and explain it in the pull request.

## Hints

- Look for a general rule first, then for published metadata of AWS's. A hint comes last,
  and its `why` says which of the two was looked at.
- Every hint has a `why` of one sentence and a `source`: a URL, or a measurement with its
  date. A source never names a resource, an account or an ARN of a real account.
- The kinds of hint are a closed set in code. A new kind is a design point: ask the
  project owner.
- The hint test takes each hint out in turn. A hint whose absence changes no plan, and
  nothing that the report says of a type, is removed, not kept in case. One whose absence stops the generator is needed, and stays.

## Generated files

- Never edit a file under `internal/services/`. Change the generator, and run
  `go run ./gen`.
- After a change to the generator, its hints or its inputs, run `make generated` as well as
  `make check`. It compares the committed files with what the generator writes, and tests
  that every hint is needed. CI cannot run it: it needs the input files that have no
  version at AWS.
- Everything generated is committed. The same inputs give the same bytes: sort every map,
  and write no date.
- Review a regeneration in this order: `gen/inputs.lock` and `go.mod`, then
  `gen/report.json` and the `plans.json` files, then a sample of the Go files.
- Three changes in a report matter most to a user: a new IAM action, a changed list of
  volatile, secret or ordered paths, and a changed ResourceId rule for a type that
  already ships. The last one would show every stored resource of the type as deleted and
  created again.

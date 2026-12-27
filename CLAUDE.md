# disco-aws

`disco-aws` is the AWS plugin of [disco](https://github.com/icearp/disco), a tool that
finds the resources in a cloud account, keeps them in one SQLite file and records what
changed between scans. This repository builds one executable, `disco-aws`. The core
starts it, asks it for one part of a scan at a time, and stores what it sends. The
plugin only reads: it never writes to an AWS account.

Almost all of its code is written by a generator that is in this repository too, under
`gen/`. The generator reads AWS's published API files.

## The design decides

The design is `docs/architecture.md` in the repository of the core,
[icearp/disco](https://github.com/icearp/disco/blob/main/docs/architecture.md), and that
is the only copy that counts. On the project owner's machine the two repositories are
beside each other, so the file is `../disco/docs/architecture.md`.

- Read these sections before you write code here: "Provider plugin code structure" with
  its eight parts, "Collection strategy and coverage", "Provider contract", "Resource
  identity" and "Unit outcomes".
- Where the code and the design disagree, the design is right until the project owner
  says otherwise. Stop, say what differs and why, and ask.
- A design point is settled or altered by the project owner. Once it is decided, the
  design changes by a pull request in `icearp/disco`, merged before the code here or
  together with it.
- "Candidate (not confirmed)" in the design marks a proposal. Do not build on one as if
  it were decided. "Not verified", "Not measured", "Inferred" and "From memory" mark
  statements nobody has checked: check one before your work depends on it.
- The names of Go packages, types and functions under `internal/` and `gen/`, and the
  layout of the tests, are yours to choose. What the code does is a design point.

## Three kinds of code

| Folder | Kind |
| --- | --- |
| `aws/`, `internal/plan/`, `internal/engine/` | Written by hand. It does not grow with the number of resource types |
| `internal/services/` | Generated. Never edited by hand |
| `gen/` | The generator, its hints and its two deny-lists |

- **`gen/` imports `internal/plan`, and nothing imports `gen/`.** The generator writes
  plans with the Go types that the engine reads them with, so the two cannot drift.
- **The engine imports no SDK package.** It runs a plan through stubs that it is given.
- **No resource collector is written by hand.** The one exception is the quota collector
  for Service Quotas.
- **A miss is cured by a better general rule, or by a hint.** Never by code for one
  resource type. `.claude/rules/generator.instructions.md` has the rules for both.

## Rules that hold everywhere in this repository

- **The plugin depends on `github.com/icearp/disco/plugin` at a tagged version, and
  never on the core.** `go.mod` has no `replace`, and no `go.work` file is committed.
- **It only reads.** No call that creates, changes or deletes anything. The two
  deny-lists in `gen/hints/` name the reads that are left out as well.
- **A scan calls each service's own API.** No service that gathers resources from others,
  such as Cloud Control, Resource Explorer or AWS Config, is called at scan time.
- **Only the runtime makes the complete claim**, never generated code. A listing that did
  not see everything must not say it did, because a complete unit is what lets the core
  record a resource as deleted.
- **Nothing linked into `disco-aws` imports `text/template` or `html/template`**, or does
  anything else that makes the linker keep unused methods. The SDK's clients are large,
  and the plugin calls a small part of them. `gen/` is not linked in, so this does not
  bind it.
- **Nothing uses reflection to turn an SDK's answer into `Properties`.** Generated
  writers do it.
- **Names follow FOCUS** where FOCUS defines a term: `SubAccountId`, never `AccountId`.
- **Never store, log or print a credential.** Put no value of a record in a log line or
  an error message.
- **Nothing from a real account is committed**: no account number, ARN, resource name or
  recorded answer. Test data is made up. Its account numbers are the ones AWS uses in
  its own documentation: `123456789012`, `111122223333` and `444455556666`. Search the
  staged change for other 12-digit numbers before each commit.
- **AWS's files that have no version upstream are not committed either.** The design,
  under part 1 of "Provider plugin code structure", gives the reason. `gen/inputs.lock`
  names each with its SHA-256.

## What counts as bad code here

In order, worst first. When one fix trades between two items, fix the earlier one.

1. **Code that lies about what happened.** It reports success after doing nothing or the
   wrong thing; it swallows an error; it reads an empty or unreadable result as "none
   exist". Here that means: a denied or failed call that ends as an empty list, a page
   that is not followed, a generator rule that leaves something out without saying so.
   The same goes for a test that passes whether the code is right or wrong, and for a
   comment, doc or name that says something the code does not do.
2. **Code that hides or mishandles a failure.**
3. **A behaviour change with no test that fails when the change is removed.**
4. **Logic copied into two places that must then agree.** Generated code that repeats
   itself is no copy: the generator is the one place.
5. **Code that is hard to read.** Nesting deeper than three levels, a function whose
   purpose does not fit in one sentence, a clever one-liner, a comment that repeats the
   code, a surprising decision with no reason written down.
6. **More than was asked.** A feature or setting nobody requested; dead code; a guard
   that cannot fire; a fallback or retry for a case that should be an error.
7. **Obvious waste.** Quadratic work on input with no bound, or a call per resource where
   the list call already gave the answer.

Apply this to code you write or change. If you see bad code outside your task, report it
with `file:line` and the item it breaks. Do not fix it unasked.

## Topic rules

| File | Applies to | Covers |
| --- | --- | --- |
| `.claude/rules/pull-requests.instructions.md` | Every pull request | What a description holds, what it leaves out, and its length |
| `.claude/rules/go.instructions.md` | Go source | Doc comments, errors, contexts, concurrency, dependencies |
| `.claude/rules/testing.instructions.md` | Tests | When the test comes first, what a test must prove, golden files |
| `.claude/rules/generator.instructions.md` | `gen/`, `internal/services/` | Inputs, rules, hints, regeneration |
| `.claude/rules/ci.instructions.md` | `.github/`, `Makefile`, `.golangci.yml` | Pinned tools, what a workflow file may do |

Several of these files began as copies of the core's. A rule that both repositories need
is changed in both.

## Branches, commits and pull requests

- Every change is made on a branch cut from `main`: `feature/` for a new capability,
  `bug/` for a fix, `chore/` for everything else. It lands by pull request only. The one
  exception is the first commit of the repository, which holds documents and no Go code.
- Commit subjects follow Conventional Commits, such as `feat(gen): plan the reads`, in 50
  characters or fewer.
- Commit or push only when the project owner asks.
- Before every commit, in this order:
  1. `make check` passes. The `Makefile` says what it runs, and pins each tool. The complexity limit is 15 per
     function, and nothing outside test files and generated files is exempt: never
     silence `gocyclo`, `gocognit` or `funlen` with `nolint`. After a change below `gen/`,
     `make generated` passes too. After a change to what the built plugin does (a
     hint, an input, a dependency, or Go code that is not a test), `make sandbox` passes too.
     It changes a real AWS account: run it only with the profiles that the project owner named
     for it, and ask when you do not know them or when the session has expired. Give it 15
     minutes and do not interrupt it: a test that is stopped deletes nothing, and what is named
     `disco-live-*`, and the scanning role, are then deleted by hand. It makes resources of a
     few types only (`live/changes_test.go`), so for a change to how another type is read, say
     in the pull request how many resources of that type were scanned, with no name and no ARN.
  2. An adversarial review, described below, has run on the diff. If the review leads
     to a change, run step 1 again before you commit.

## Review before every commit

The project owner asked for this as a standing request. It allows starting one review
agent at a time, for each commit, without asking each time. It does not allow a workflow,
or more agents than the review needs: ask first for those.

- Every change qualifies: code, tests, hints, configuration and docs. For generated code
  the reviewer reads the change to the generator, the plans and the report, and samples
  the Go files.
- The reviewer is a fresh agent that is given the change and told to attack it. It is not
  given your conclusion. It may not edit files in the repository.
- The reviewer gets the brief in `.claude/review-brief.md`, with its bracketed parts
  filled and nothing else added.
- A report that skips a verdict, or gives "no issues" with no evidence, is not a pass.
  Send the same brief again.
- A finding is a hypothesis. Reproduce it before you accept it or dismiss it.
- Fix what is real. Report what you dismissed and why.
- Stop when a round finds nothing that changes behaviour or text a user reads. Two
  rounds at most, unless the second finds a serious defect.

## Bugs

- A bug that is reported and that you have confirmed gets a GitHub issue before any fix.
  The issue stands alone: what was seen, what was expected, how to reproduce it, and the
  cause with its `file:line`. It holds nothing from a real account.
- The fix is made on a `bug/` branch, and its pull request says `Fixes #n`.
- A defect you come across while doing other work is reported, not fixed in the branch
  you are on.

## Reporting

- Say what you measured, what you inferred and what you guessed, and keep them apart.
- Never invent a fact, a source or a number. A figure carries its date and how it was
  measured.
- Report a failing check with its output. Do not read a result through a pipe that hides
  the exit status.

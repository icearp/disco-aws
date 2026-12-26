---
paths:
  - "**/*_test.go"
  - "**/testdata/**"
---

# Testing

## Write the test first where the design gives the answer

Where the design states what the code must do, the test is written before the code. This
holds for each rule of the generation table, each kind of hint, each rule of the engine,
the sorting of error codes and each line of a build step's "Done when" check.

1. Write the test from the design's text, not from code you have in mind. Name the
   section it comes from in the test's doc comment.
2. Run it and see it fail for the reason you expect. A test that fails only because it
   does not compile has not been seen to fail yet: add the empty function, and run it
   again.
3. Write the least code that makes it pass.
4. Tidy the code with the test passing.

Why: a test written after the code tends to repeat what the code does, mistakes
included. A test written from the design is a second, independent statement of the rule.

- If the design does not say what the result should be, do not guess one into a test.
  Stop and ask: it is a gap in the design.
- Where no expected result can be stated up front, explore first. Build a throwaway spike,
  learn what the result should be, discard the spike, then write the tests before the real
  code. Spike code is never merged.
- A bug fix starts with a test that fails because of the bug.

## What a test must prove

- See every new test fail once before you trust it. Break the code it guards, or write
  the test first, and check that it fails for the reason you expect.
- A behaviour change comes with a test that fails when the change is taken out.
- Test what a caller can observe: a returned value, a stored row, a line of output, an
  exit code. Do not pin a test to internals that a harmless refactor would move.
- Assert on an error's type or code with `errors.Is` or `errors.As`, never on its text.
- Test the refusal as well as the success. For each rule, one case where it applies and
  one where it must not. In this codebase the cases that must not happen matter most: a
  listing that did not see every page, or whose call was denied, makes no complete claim.
- Assert the whole result where it is small. A check for one field passes while the
  others are wrong.
- A test that cannot fail is worse than no test. Watch for an assertion inside a loop
  that never runs, a check that some text is absent when that text no longer exists
  anywhere, and a subject replaced by its own mock.

## Fakes and made-up data

- Replace only what the test cannot own: AWS, the network, the clock. The engine's tests
  run made-up plans through made-up calls, with no SDK. No test on a pull request calls
  AWS or needs credentials.
- A rule test runs the plan stage on the types of a small made-up service, one case per
  generation rule and per kind of hint. It uses no file of AWS's, so an update of a model
  cannot change what it expects.
- The tests that need AWS's real files are behind the build tag `inputs`. `make generated`
  runs them, and `make check` does not.
- What a live scan shows about AWS becomes a made-up test case, with a dated note of what
  was measured. The answer itself is never committed.

## Golden files

- A golden file is reviewed like code. Read the diff before you accept a regenerated
  file, and say in the change what moved and why.
- Never regenerate a golden file to make a failing test pass without knowing why it
  failed.
- The committed plans and generated code are golden files too: they are what the
  generator writes from the inputs that `gen/inputs.lock` names.
- Nothing from a real account goes into `testdata/`. `CLAUDE.md` has the account numbers
  to use.

## Time, order and chance

- No `time.Sleep`. Wait for a state with a deadline, or inject a clock.
- A test does not depend on map order, on the order tests run in, or on another test's
  leftovers. Use `t.TempDir()` for files.
- A test that uses random input logs its seed, so a failure can be run again.

## Reading results

- Read a test run's exit status directly. Do not pipe the run through `tail` or `grep`
  and then trust what is left.
- An exit status of 0 does not show that a test ran. A package with no test files
  prints `?` and `[no test files]`. A run whose `-run` pattern matches nothing prints
  `ok` and `[no tests to run]`. A package whose every test was skipped prints `ok`.
  Check that the tests you wrote ran: run them with `-v` and look for their names. A
  result marked `(cached)` is an earlier run; use `-count=1` when you need a new one.
- Report skipped tests as skipped, with the reason.

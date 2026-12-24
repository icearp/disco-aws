---
paths:
  - "**/*.go"
  - "**/go.mod"
---

# Go

## Comments

- Every exported identifier has a doc comment in the form go.dev/doc/comment describes.
  It starts with the identifier's name and says what the thing does, not how. A
  function that returns a boolean "reports whether".
- A doc comment states what a caller cannot see in the signature: whether a type is safe
  for use by several goroutines, whether its zero value is usable, who closes what, and
  which errors a caller can test for.
- A doc comment that states a guarantee is a claim. A test must be able to fail when the
  guarantee is broken. Until one does, do not write the guarantee.
- Inside a function, write no comment unless it gives a reason the code cannot show.
  Never restate the code. Never write a count or a status that will change ("three
  callers", "not used yet"). A `TODO` is the one status allowed, in the form given below.
- A comment that gives a reason says one of three things: why this way and not the
  obvious way, what breaks if someone changes it, or which outside fact forces it. Name
  the fact and where it comes from, such as a section of the design or AWS's documented
  behaviour. Test it this way: if the comment were deleted, would
  a careful reader make a mistake? If not, delete it.

- A comment describes the code as it is now. How the code got here belongs in the commit
  message and the pull request: no "used to", "changed from", "fixed the bug where", no
  date of a change and no names. A measured figure still carries the date it was measured. The one exception is a workaround for a fault outside this
  repository: say what the fault is, link to its report, and say what to check before
  the workaround can go.
- A `TODO` is a status, and a status goes stale. Write one only with the number of an
  open issue, as `// TODO(#123): what is missing`, and put the detail in the issue. Do
  not write `FIXME`, `HACK` or `XXX`: fix it, or open the issue.

## Errors

- Check every returned error. `_ =` on an error needs a comment that says why the error
  cannot matter, and "cannot happen" is not a reason.
- Wrap with `%w` and add what this function was doing and with what:
  `fmt.Errorf("open store %q: %w", path, err)`. Do not repeat what the wrapped error
  already says.
- Callers tell errors apart with `errors.Is` and `errors.As`, on a sentinel, a type or a
  code. Never compare or search the message text.
- An error that crosses the plugin boundary carries one of the contract's error codes.
  The core decides what a scan unit's outcome is from the code, never from text. An SDK
  error is told apart by its type or its error code, never by its message.
- An empty result and a failed read are different values. Never turn a failed or partial
  read into an empty list. A unit that did not see everything must not say it did.
- Do not add a fallback or a retry for a case that should be an error. The design says
  which failures are retried, and how often.

## Contexts and concurrency

- A function that does I/O or can block takes a `context.Context` as its first
  parameter and stops when it is cancelled. Where the design gives a signature in the
  provider contract, the design's signature stands. Do not store a context in a struct.
- Every goroutine has an owner that waits for it. Use `sync.WaitGroup.Go`; never start
  one that nothing waits for.
- Wait for a state, never for a length of time. No `time.Sleep` to let something finish.
- Run the tests with the race detector, through `make check`.

## Style

- `any`, not `interface{}`.
- Return early. Keep the normal path at the left margin and no deeper than three levels.
- A function does one thing that fits in one sentence. Split it when it does not.
- Accept the narrowest interface that the function uses. Define an interface where it is
  used, and only when there is more than one implementation, a test needs one, or the
  design names it.
- No package-level mutable state. Pass dependencies in.
- No option, flag or parameter that nothing uses.

## Dependencies

- The standard library first. A new module needs a reason that outweighs its size: the
  executable has a size budget.
- The plugin links the contract module, `github.com/icearp/disco/plugin`, and AWS's SDK
  for Go with what that needs. Ask the project owner before it links anything else.
- Before a change adds a module to `go.mod`, read the module's licence yourself, and that
  of each indirect module the change adds. The allowed licences are MIT, 0BSD,
  BSD-2-Clause, BSD-3-Clause, ISC, Apache-2.0 and MPL-2.0. `make check` has a licence
  check as well. It does not replace your reading: it does not see an import that the
  build on the checking machine leaves out, it reads one licence file per package, and it
  names a text by the licence that the text resembles, so a restriction added to a
  licence passes.
- When the licence check fails, ask the project owner. Do not change the `licences`
  target of the `Makefile` or its list, and do not move the import to where the check
  does not look.
- AWS's SDK is raised together with the API models that the generator reads:
  `.claude/rules/generator.instructions.md` says how.
- A tool that a check depends on is pinned to a version. Never `@latest`.

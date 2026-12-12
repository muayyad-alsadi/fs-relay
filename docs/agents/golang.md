# Go coding standard

Read this file before you edit any `.go` file. The key words MUST, MUST NOT,
SHOULD, SHOULD NOT, and MAY are used as in RFC 2119 and RFC 8174.

## Errors

- Return an error, or log it. You MUST NOT do both.
- Wrap with context: `fmt.Errorf("mkdir %s: %w", name, err)`.
- Match with `errors.Is` or `errors.As`. You MUST NOT compare error strings.
- An errno travels as a number: the Linux number on every platform.
  `internal/local` returns `syscall.Errno` or wraps it. One table in
  `internal/wire` (`ErrnoToWire`, `ErrnoFromWire`) converts both ways; on
  Linux it is the identity. Open and rename flags use `OpenToWire` and
  `RenameToWire` the same way.
- No `panic` outside a startup invariant.

## Functions

- Use guard clauses and early returns. No `else` after a `return`.
- One level of abstraction per function: it decides, or it does I/O. Not both.
- Keep a function under about 40 lines, and nesting under four levels.
- Keep cognitive complexity (ccx) at 15 or less. `just lint` fails a new or
  changed function above 15. A flat `switch` over a closed set MAY go above
  15. Only a human accepts it. Suggest
  `just ack complexity <file> "<reason>"` to the human, and do not run it.
  See [ripwire.md](ripwire.md).
- `just complexity <package>` lists the most complex functions. Check it
  after each edit.
- If a block needs a comment to say what it does, extract it. Use the
  comment as the function name.
- A boolean parameter that flips behavior is two functions. Write two.
- Use a `switch` over a closed set (the method names), not an if-chain.
  Dispatch through one table of method to handler.

## Types and seams

- Pass the concrete type until a second implementation exists. Then declare
  the smallest interface at the consumer.
- No interface with one implementation and one caller. No `XxxManager` or
  `XxxService` that only forwards calls.
- Dependencies arrive through the constructor. No package-level mutable
  state. No `init()`.
- `internal/wire` MUST NOT import `net/http`, go-fuse, or `os`.
- Only `internal/local` touches the filesystem. It resolves every path under
  `data/<namespace>/` in one function that refuses escape.

## Structure

- One entry point. One exit per branch. Iterate once and collect, then act.
- Prefer a data table (method handlers, errno mappings) to a chain of
  special cases.
- Each indirection MUST earn its place: a second caller, a seam that a test
  cannot get in a different way, or a real boundary (HTTP, FUSE, syscalls).
- If the body of a wrapper is one call, delete the wrapper.

## Concurrency

- `context.Context` is the first parameter. You MUST NOT store it in a
  struct.
- Each goroutine has an owner and a shutdown path. `Close` waits for it.
- Each background routine takes a `context.Context`. Put `defer cancel()`
  on the line after you create a timeout context.
- The inode map and the handle table each have one owner that guards them.
  You MUST NOT hold their lock across file I/O or a network call.
- A lock waiter holds no mutex while it waits on its connection.

## Build and hygiene

- Standard library first. The modules in `go.mod` are allowed. Ask before
  you add one more.
- Keep cgo off. The build stays pure Go.
- Keep each file under 1,000 lines. Generated files do not count.
- Do not hand-edit `internal/wire/fsrelay_generated.go`. Run `just flatc`.
- New exported identifiers have doc comments.
- A new operation has a test in `internal/local` and a golden case in
  `internal/wire`.

## Security and trust boundaries

- Validate every CLI flag and every stdin reader.
- Enforce UID ownership where a file can come from another user.
- Use mode 0600 for sensitive files, such as a token or a temporary file
  that holds one.

## Release behavior

- Release builds check for a new version at most once each 12 hours, in the
  background. The user can turn the check off.
- `update` replaces the binary in place. It MUST NOT run `sudo`. If the
  directory is not writable, it tells the user the command to rerun.

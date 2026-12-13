### Added

- `fs-relay`, the server, now runs on macOS, on Apple silicon and Intel.
  It is in `fs-relay-macos-universal.zip` with `fs-relay-bind`, and it
  needs no macFUSE. Linux and Mac mounts can use it.
- On a Mac disk that ignores letter case or the Unicode form of names,
  each file has one identity for every mount, whatever spelling is used.
  A file with more than one hard link is the exception: each spelling
  has its own identity, and locks taken through two spellings do not
  conflict.
- `fs-relay update` on a Mac installs from the universal zip.

### Fixed

- A Mac mount now sends file open and rename options in the form the
  server expects. Before, the server could read a Mac option as a
  different one: for example, "create" as "truncate".
- After a mount reconnects, it asks the server for file attributes
  again. Before, a file that changed while the mount was away could
  show its old size.
- When a write fails part way, other mounts now drop their copy of the
  file. Before, they could keep showing the old bytes.
- A copy inside one file between overlapping ranges is now refused, as
  on Linux. Before, a Mac server could write the wrong bytes.

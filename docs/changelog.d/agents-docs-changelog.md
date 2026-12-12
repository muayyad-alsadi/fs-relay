### Added

- `CHANGELOG.md` lists the changes in each release, from v0.1.0 on.
- For contributors: `just lint` checks code quality with ripwire. It fails
  when a new or changed function is too complex or too deeply nested.
  `just complexity <package>` lists the most complex functions.
- For contributors: `just ack` accepts one quality finding at a time, with a
  reason that names where the decision is recorded.
- For contributors: `ap` applies a batch of file edits in one step and
  prints a short report. `docs/agents/ansible.md` shows how to use it.

### Changed

- For contributors: ripwire is now required to run `just lint`. Get it
  from https://github.com/redhat-et/ripwire/releases.
- A release is built only after the full test suite passes.

### Fixed

- A directory with more than about 15,000 entries can now be listed. Before,
  `ls` failed with an I/O error, and over the websocket the mount lost its
  connection.
- A damaged reply from the server now gives an error. Before, it could
  crash a request inside the mount.
- After the mount reconnects, it no longer shows old small files or old
  directory listings that changed while it was offline.
- `resolve` has one size rule that a client can check before it sends: at
  most 32 path steps. A large request can no longer drop the connection.

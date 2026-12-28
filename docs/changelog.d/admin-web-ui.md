### Added

- An admin page at `/ui/` on the server. Sign in with the admin token, which the server prints at start or reads from `-admin-token` or `-admin-token-file`, to see the connected mounts of each namespace, browse its files, download a file, or upload one. Connected mounts see an uploaded file at once. The page is on by default; `-no-ui` turns it off.
- After an upgrade, the server prints a new line at each start, `fs-relay: admin token ...`, also when you pass `-token`. A service log can keep that secret. Pass `-admin-token-file` or `-no-ui` to avoid it.

### Changed

- The server refuses a `-token-file` that belongs to another user. The owner must be root or the user that runs `fs-relay`. If you start the server with `sudo` and your own token file, give the server's file to root (`sudo chown root <file>`) and keep a separate user-owned mode-0600 copy for `fs-relay-bind -token-file`; do not point the mount at the root-owned file.

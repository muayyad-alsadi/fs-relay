### Added

- An admin page at `/ui/` on the server. Sign in with the admin token, which the server prints at start or reads from `-admin-token` or `-admin-token-file`, to see the connected mounts of each namespace, browse its files, download a file, or upload one. Connected mounts see an uploaded file at once. The page is on by default; `-no-ui` turns it off.

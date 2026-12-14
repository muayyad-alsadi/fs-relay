### Added

- `fs-relay router` distributes read-only traffic across multiple `fs-relay` backends holding identical files, rejects writes as read-only, retries failed HTTP file reads on healthy backends, and exposes `GET /healthz` for readiness probes.

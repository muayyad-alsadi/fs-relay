### Changed

- Large directories now stream in pages instead of loading every entry into
  server and mount memory at once, and closing a listing early frees its
  server resources immediately.
- Directory prefetching stays within a fixed memory budget and skips
  oversized subdirectories instead of pulling them into one batch.
- Small-file prefetching now packs more tiny files into each transfer up to
  the 1 MiB budget.
- Namespace names can now be up to 255 bytes long, matching the host
  filesystem limit.
- Mount caches now evict least-recently-used files and directory listings
  when full instead of freezing on the earliest entries.

### Fixed

- A burst of cache invalidations from other mounts can no longer block the
  mount's websocket reader or stall pending reads.

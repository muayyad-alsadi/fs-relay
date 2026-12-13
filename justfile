set shell := ["bash", "-eu", "-o", "pipefail", "-c"]

version := `git describe --tags --always --dirty 2>/dev/null || echo devel`
ldflags := "-s -w -X main.version=" + version

# list the recipes
default:
    @just --list --unsorted

# production binaries in this directory
build:
    just _bin fs-relay ./cmd/fs-relay
    just _bin fs-relay-bind ./cmd/fs-relay-bind

# unit tests; extra go test arguments replace ./... (just test -run TestX ./cmd/fs-relay-bind)
test *args="./...":
    go test {{ args }}

# unit tests under the race detector; same arguments as test
race *args="./...":
    go test -race {{ args }}

# rewrite every Go file with gofmt
fmt:
    gofmt -w .

# gofmt, vet, and unit tests
check:
    files="$(gofmt -l .)"; test -z "$files" || { printf '%s\n' "$files"; exit 1; }
    go vet ./...
    just test

# everything "done" requires: check, race, and the Darwin vet
verify:
    just check
    just race
    just check-darwin

# benchmarks, no tests; e.g. just bench RouteSpread ./cmd/fs-relay-bind 10
bench pattern="." pkgs="./cmd/fs-relay-bind ./internal/wire ./internal/local" count="10":
    go test -run '^$' -bench {{ quote(pattern) }} -benchmem -count {{ count }} {{ pkgs }}

# remove built binaries, test binaries, and dist/
clean:
    rm -f fs-relay fs-relay-bind ./*.test
    rm -rf dist

# name and package, one pair per line. Both release tarballs contain every one of these.
bins := "
fs-relay ./cmd/fs-relay
fs-relay-bind ./cmd/fs-relay-bind
"

# name and package, one pair per line. Each becomes one file in the macOS zip.
darwin_bins := "
fs-relay ./cmd/fs-relay
fs-relay-bind ./cmd/fs-relay-bind
"

# linux tarballs in dist/, one per architecture
release:
    mkdir -p dist
    just _pack amd64
    just _pack arm64

# darwin binaries in dist/darwin-<arch>/, built on Linux
darwin-slices:
    just _darwin-slice arm64
    just _darwin-slice amd64

# go vet of every package for Darwin, both architectures
check-darwin:
    GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go vet ./...
    GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 go vet ./...

# client tests under the race detector; runs on macOS
test-client:
    go test -race ./cmd/fs-relay-bind ./internal/client ./internal/wire

# server tests under the race detector; runs on macOS
test-server:
    go test -race ./cmd/fs-relay ./internal/local ./internal/wire

# one universal (arm64 + amd64) binary per darwin_bins entry, zipped; needs macOS
macos-zip:
    #!/usr/bin/env bash
    set -euo pipefail
    rm -rf dist/macos dist/fs-relay-macos-universal.zip
    mkdir -p dist/macos
    while read -r name pkg; do
        [ -n "$name" ] || continue
        just _macos-universal "$name"
    done <<< {{ quote(darwin_bins) }}
    ditto -c -k --norsrc --noextattr dist/macos dist/fs-relay-macos-universal.zip

# sha256 of the Linux tarballs and the macOS zip, in dist/checksums.txt
checksums:
    #!/usr/bin/env bash
    set -euo pipefail
    cd dist
    shopt -s nullglob
    files=(fs-relay-linux-*.tar.gz)
    [ "${#files[@]}" -gt 0 ] || { echo "checksums: no fs-relay-linux-*.tar.gz in dist/" >&2; exit 1; }
    [ -f fs-relay-macos-universal.zip ] || { echo "checksums: dist/fs-relay-macos-universal.zip is missing" >&2; exit 1; }
    files+=(fs-relay-macos-universal.zip)
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "${files[@]}" > checksums.txt
    else
        shasum -a 256 "${files[@]}" > checksums.txt
    fi

# regenerate internal/wire/fsrelay_generated.go from the schema
flatc:
    flatc --go --gen-onefile --go-namespace wire -o internal/wire internal/wire/fsrelay.fbs
    gofmt -w internal/wire/fsrelay_generated.go

[private]
_bin name pkg:
    go build -trimpath -ldflags={{ quote(ldflags) }} -o {{ name }} {{ pkg }}

[private]
_pack arch:
    #!/usr/bin/env bash
    set -euo pipefail
    stage="dist/linux-{{arch}}"
    rm -rf "$stage"
    mkdir -p "$stage"
    names=()
    while read -r name pkg; do
        [ -n "$name" ] || continue
        CGO_ENABLED=0 GOOS=linux GOARCH={{arch}} just _bin "$stage/$name" "$pkg"
        names+=("$name")
    done <<< {{ quote(bins) }}
    tar -C "$stage" -czf "dist/fs-relay-linux-{{arch}}.tar.gz" "${names[@]}"
    rm -rf "$stage"

[private]
_darwin-slice arch:
    #!/usr/bin/env bash
    set -euo pipefail
    stage="dist/darwin-{{arch}}"
    rm -rf "$stage"
    mkdir -p "$stage"
    while read -r name pkg; do
        [ -n "$name" ] || continue
        CGO_ENABLED=0 GOOS=darwin GOARCH={{arch}} just _bin "$stage/$name" "$pkg"
    done <<< {{ quote(darwin_bins) }}

# lipo one name from both slices into dist/macos/, then check it
[private]
_macos-universal name:
    #!/usr/bin/env bash
    set -euo pipefail
    out="dist/macos/{{name}}"
    lipo -create -output "$out" "dist/darwin-arm64/{{name}}" "dist/darwin-amd64/{{name}}"
    archs=" $(lipo -archs "$out") "
    case "$archs" in *" x86_64 "*) ;; *) echo "{{name}}: no x86_64 slice" >&2; exit 1 ;; esac
    case "$archs" in *" arm64 "*) ;; *) echo "{{name}}: no arm64 slice" >&2; exit 1 ;; esac
    codesign --verify --arch arm64 "$out"
    chmod 0755 "$out"

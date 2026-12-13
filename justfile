set shell := ["bash", "-eu", "-o", "pipefail", "-c"]

version := `git describe --tags --always --dirty 2>/dev/null || echo devel`
ldflags := "-s -w -X main.version=" + version
# pinned in the recipe, not in go.mod, so the binaries keep their dependencies
goimports := "go run golang.org/x/tools/cmd/goimports@v0.54.0"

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

# fix imports and format every Go file in place, then fail on new complexity debt (ripwire --quality-delta vs HEAD)
lint:
    #!/usr/bin/env bash
    set -euo pipefail
    command -v ripwire >/dev/null 2>&1 || { echo "lint: ripwire is required: https://github.com/redhat-et/ripwire/releases" >&2; exit 1; }
    {{ goimports }} -w .
    gofmt -w .
    # ripwire fails (exit 2) only when existing code gets worse; also fail on
    # a new function over the complexity or nesting bar. Generated code and CI YAML are skipped.
    out="$(ripwire . --quality-delta --exclude=_generated.go --exclude=.github/workflows/ --legend=compact)" || { printf '%s\n' "$out"; echo "lint: fix the gating rows. Only a human may accept one: just ack KIND PATH \"REASON\"" >&2; exit 1; }
    printf '%s\n' "$out"
    if grep -Eo '<r kind="(complexity|nesting)"[^>]*>' <<< "$out" | grep -q .; then
        echo "lint: a function is over the complexity or nesting bar; split it (docs/agents/golang.md)" >&2
        exit 1
    fi
    # every accepted finding added on this branch must give a checkable reason
    base="$(git merge-base HEAD main 2>/dev/null || git rev-parse HEAD)"
    python3 scripts/ack.py --check "$base"

# humans only: accept the open ripwire rows of one KIND in one PATH; the reason must name a record (L5, #12, docs/...)
[positional-arguments]
ack kind path reason:
    @python3 scripts/ack.py "$@"

# the most complex functions under a path, from ripwire; e.g. just complexity cmd/fs-relay-bind 10
[positional-arguments]
complexity path top="10":
    @python3 scripts/complexity.py "$@"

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
# BEGIN ap: sizes

# compiled size of functions in the server binary, and the compiler's
# inline choices for them; e.g. just sizes 'rawRead|openFlags'
sizes pattern:
    #!/usr/bin/env bash
    set -euo pipefail
    bin=$(mktemp)
    trap 'rm -f "$bin"' EXIT
    go build -trimpath -o "$bin" ./cmd/fs-relay
    syms=$(go tool nm -size -sort address "$bin")
    printf '%s\n' "$syms" | grep -E {{ quote(pattern) }} | awk '{print $2, $3, $4}' | sort -k3 || true
    diag=$(go build -gcflags=-m -o /dev/null ./cmd/fs-relay ./internal/local 2>&1)
    printf '%s\n' "$diag" | grep -E {{ quote(pattern) }} | grep -E 'can inline|inlining call' | sort -u || true
# END ap: sizes
# BEGIN ap: sizes-diff

# compiled size of every server function against another revision; only
# changed rows print; e.g. just sizes-diff main
sizes-diff rev:
    #!/usr/bin/env bash
    set -euo pipefail
    export LC_ALL=C
    tmp=$(mktemp -d)
    trap 'git worktree remove --force "$tmp/base" >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT
    git worktree add -q --detach "$tmp/base" {{ quote(rev) }}
    (cd "$tmp/base" && go build -trimpath -o "$tmp/old" ./cmd/fs-relay)
    go build -trimpath -o "$tmp/new" ./cmd/fs-relay
    for v in old new; do
        go tool nm -size "$tmp/$v" | awk '$3=="T"||$3=="t"{print $4, $2}' | grep -E '^(main\.|fs-relay/internal/)' | sort > "$tmp/$v.sz"
    done
    echo "function old new ($(wc -l < "$tmp/old.sz") functions at {{ rev }})"
    join -a1 -a2 -e MISSING -o 0,1.2,2.2 "$tmp/old.sz" "$tmp/new.sz" | awk '$2!=$3'
# END ap: sizes-diff
# BEGIN ap: roles

# the Ansible roles in .agents/roles, one line each: what it does, and its
# vars (? marks an optional var)
roles:
    #!/usr/bin/env bash
    set -euo pipefail
    for d in .agents/roles/*/; do
        ansible-doc -t role -r .agents/roles --json "$(basename "$d")" 2>/dev/null |
            python3 -c 'import json, sys
    for name, doc in json.load(sys.stdin).items():
        m = doc["entry_points"]["main"]
        opts = ", ".join("`%s`%s" % (k, "" if v.get("required") else "?") for k, v in m.get("options", {}).items())
        print("- `%s`: %s Vars: %s." % (name, m["short_description"], opts))'
    done

# write the `just roles` list into docs/agents/ansible.md
roles-doc:
    .agents/ap.py < .agents/roles-doc.yml

# the tests of each role in .agents/roles, and of the agent hooks
test-agents:
    #!/usr/bin/env bash
    set -euo pipefail
    for t in .agents/roles/*/tests/test_*.py; do python3 "$t"; done
    for t in .agents/roles/*/tests/test.yml; do
        out=$(.agents/ap.py < "$t" 2>&1) || { printf '%s\n' "$out"; echo "FAIL $t" >&2; exit 1; }
        echo "ok   $t"
    done
    python3 .agents/hooks/test_ripwire_first.py
# END ap: roles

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

# move docs/changelog.d/<slug>.md fragments into CHANGELOG.md; e.g. just collect-changelog v0.3.1 slug1 slug2
[positional-arguments]
collect-changelog version +slugs:
    @python3 scripts/collect_changelog.py "$@"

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

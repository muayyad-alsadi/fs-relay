#!/usr/bin/env python3
"""Collect changelog fragments into CHANGELOG.md for one release.

Usage: collect_changelog.py VERSION SLUG [SLUG ...]

Each slug names docs/changelog.d/<slug>.md. A fragment holds "### <Section>"
headings with bullets under them. The script merges the sections of all
fragments in the standard order, puts the new release above the previous one
in CHANGELOG.md, and deletes the fragments it used.
"""

import datetime
import pathlib
import re
import sys

SECTIONS = ["Added", "Changed", "Deprecated", "Removed", "Fixed", "Security"]
ROOT = pathlib.Path(__file__).resolve().parent.parent
FRAGMENTS = ROOT / "docs" / "changelog.d"
CHANGELOG = ROOT / "CHANGELOG.md"
HEADING = re.compile(r"^###\s+(.+?)\s*$")
RELEASE = re.compile(r"^## \[")


def fail(msg):
    sys.exit(f"collect-changelog: {msg}")


def parse(path):
    """Return {section: [lines]} for one fragment."""
    sections = {}
    current = None
    for n, line in enumerate(path.read_text().splitlines(), 1):
        m = HEADING.match(line)
        if m:
            current = m.group(1)
            if current not in SECTIONS:
                fail(f"{path.name}:{n}: unknown section {current!r}; "
                     f"use one of {', '.join(SECTIONS)}")
            sections.setdefault(current, [])
            continue
        if current is None:
            if line.strip():
                fail(f"{path.name}:{n}: text before the first ### heading")
            continue
        sections[current].append(line)
    return {k: trim(v) for k, v in sections.items() if trim(v)}


def trim(lines):
    while lines and not lines[0].strip():
        lines = lines[1:]
    while lines and not lines[-1].strip():
        lines = lines[:-1]
    return lines


def release_block(version, date, fragments):
    merged = {name: [] for name in SECTIONS}
    for path in fragments:
        for name, lines in parse(path).items():
            merged[name].extend(lines)
    out = [f"## [{version}] - {date}", ""]
    for name in SECTIONS:
        if merged[name]:
            out += [f"### {name}", ""] + merged[name] + [""]
    if len(out) == 2:
        fail("the fragments hold no entries")
    return out


def insert(text, block, version):
    lines = text.splitlines()
    if any(line.startswith(f"## [{version}]") for line in lines):
        fail(f"CHANGELOG.md already has {version}")
    at = next((i for i, line in enumerate(lines) if RELEASE.match(line)),
              len(lines))
    return "\n".join(lines[:at] + block + lines[at:]).rstrip("\n") + "\n"


def main(argv):
    if len(argv) < 3:
        fail("usage: just collect-changelog VERSION SLUG [SLUG ...]")
    version, slugs = argv[1], argv[2:]
    if not re.fullmatch(r"v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?", version):
        fail(f"version {version!r} is not like v1.2.3")
    slugs = [s.removesuffix(".md") for s in slugs]
    bad = [s for s in slugs if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*", s)]
    if bad:
        fail(f"bad slug: {', '.join(bad)}; use letters, digits, '.', '_', '-'")
    paths = [FRAGMENTS / f"{s}.md" for s in slugs]
    missing = [p.name for p in paths if not p.is_file()]
    if missing:
        fail(f"no fragment in docs/changelog.d/: {', '.join(missing)}")
    if len(set(paths)) != len(paths):
        fail("a slug is given more than once")
    date = datetime.date.today().isoformat()
    block = release_block(version, date, paths)
    CHANGELOG.write_text(insert(CHANGELOG.read_text(), block, version))
    for p in paths:
        p.unlink()
    print(f"CHANGELOG.md: added {version} from {len(paths)} fragment(s)")


if __name__ == "__main__":
    main(sys.argv)

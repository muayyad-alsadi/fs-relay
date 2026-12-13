#!/usr/bin/env python3
"""Print the most complex functions under one path, from ripwire --metrics.

Usage: complexity.py PATH [TOP]

PATH is a file or a directory, relative to the repo root. Test files are left
out. Each row shows cognitive complexity (ccx), cyclomatic complexity (cx),
nesting, lines, whether an indexed test reaches the function, and where it is.
"""

import pathlib
import re
import subprocess
import sys

BAR = 15
ROOT = pathlib.Path(__file__).resolve().parent.parent
ATTR = re.compile(r'(\w+)="([^"]*)"')
TAG = re.compile(r"<(f|s) ([^>]*?)/?>")


def fail(msg):
    sys.exit(f"complexity: {msg}")


def metrics():
    try:
        out = subprocess.run(
            ["ripwire", ".", "--metrics", "--top-k=100000", "--exclude=_generated.go", "--legend=compact"],
            cwd=ROOT, capture_output=True, text=True, check=True).stdout
    except FileNotFoundError:
        fail("ripwire is required: https://github.com/redhat-et/ripwire/releases")
    except subprocess.CalledProcessError as e:
        fail(f"ripwire failed: {e.stderr.strip()}")
    return out


def rows(xml, prefix):
    path = None
    for kind, attrs in TAG.findall(xml):
        a = dict(ATTR.findall(attrs))
        if kind == "f":
            path = a.get("p", "")
            continue
        if "ccx" not in a or a.get("t") not in ("fn", "method"):
            continue
        if prefix and path != prefix and not path.startswith(prefix + "/"):
            continue
        if path.endswith("_test.go"):
            continue
        yield path, a


def main(argv):
    if len(argv) not in (2, 3):
        fail("usage: just complexity PATH [TOP]")
    prefix = argv[1].removeprefix("./").rstrip("/")
    if prefix == ".":
        prefix = ""
    top = int(argv[2]) if len(argv) == 3 else 10
    found = sorted(rows(metrics(), prefix), key=lambda r: -int(r[1]["ccx"]))
    if not found:
        fail(f"no functions under {prefix!r}")
    print(f"{'ccx':>4} {'cx':>4} {'nest':>4} {'lines':>5} tested  function")
    for path, a in found[:top]:
        name = f"{a['sc']}.{a['n']}" if a.get("sc") else a["n"]
        mark = "!" if int(a["ccx"]) > BAR else " "
        tested = "yes" if a.get("tested") == "1" else "no"
        print(f"{a['ccx']:>3}{mark} {a.get('cx', '?'):>4} {a.get('nest', '?'):>4} "
              f"{a.get('loc', '?'):>5} {tested:<6}  {name} ({path})")
    print(f"! = over the bar of ccx {BAR}")


if __name__ == "__main__":
    main(sys.argv)

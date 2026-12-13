#!/usr/bin/env python3
"""Accept one ripwire quality finding, with a reason that can be checked.

Only a human runs this: it needs a terminal and asks for confirmation.

Usage:
  ack.py KIND PATH REASON   accept the open rows of KIND in PATH
  ack.py --check BASE       check every ack added since git ref BASE

ripwire --quality-ack accepts every open row at once, with one reason. This
script runs it, then keeps only the new rows of KIND in PATH, so one reason
covers one finding. A reason must be at least 30 characters and name where
the decision is recorded: a limit (L5), an issue (#12 or a URL), or a file
under docs/, goals/, SPEC.md, ROADMAP.md, or AGENTS.md.
"""

import pathlib
import re
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
ACKS = ROOT / ".ripwire_quality_acks"
EXCLUDES = ["--exclude=_generated.go", "--exclude=.github/workflows/"]
REF = re.compile(r"\bL\d+\b|#\d+|https?://|docs/|goals/|SPEC\.md|ROADMAP\.md|AGENTS\.md")
MIN_REASON = 30


def fail(msg):
    sys.exit(f"ack: {msg}")


def reason_problem(reason):
    if len(reason.strip()) < MIN_REASON:
        return f"the reason is shorter than {MIN_REASON} characters"
    if not REF.search(reason):
        return ("the reason names no record: add a limit (L5), an issue "
                "(#12 or a URL), or a file (docs/, goals/, SPEC.md, ROADMAP.md, AGENTS.md)")
    return None


def split(text):
    """Return the header lines and the ack lines of an acks file."""
    lines = text.splitlines()
    return [l for l in lines if not l.startswith("ack ")], [l for l in lines if l.startswith("ack ")]


def reason_of(line):
    """The reason is the text after the fixed fields and the key=value fields."""
    fields = line.split(" ")[4:]
    while fields and re.fullmatch(r"[a-z]+=\S*", fields[0]):
        fields = fields[1:]
    return " ".join(fields)


def accept(kind, path, reason):
    if not (sys.stdin.isatty() and sys.stdout.isatty()):
        fail("only a human may accept a finding; run this in a terminal (AGENTS.md)")
    problem = reason_problem(reason)
    if problem:
        fail(problem)
    existed = ACKS.exists()
    before = ACKS.read_text() if existed else ""
    header, old = split(before)
    committed = False
    try:
        run = subprocess.run(["ripwire", ".", "--quality-delta", *EXCLUDES, f"--quality-ack={reason}"],
                             cwd=ROOT, capture_output=True, text=True)
        if run.returncode not in (0, 2):
            fail(f"ripwire failed: {run.stderr.strip()}")
        _, after = split(ACKS.read_text())
        added = [l for l in after if l not in set(old)]
        keep = [l for l in added if l.split(" ")[1].split(":")[0] == kind and f" p={path}:" in l]
        if not keep:
            fail(f"no open {kind} row in {path}; nothing accepted")
        for line in keep:
            print(f"  {line}")
        try:
            answer = input(f"Accept these {len(keep)} row(s)? Type yes: ").strip()
        except (KeyboardInterrupt, EOFError):
            fail("not accepted")
        if answer != "yes":
            fail("not accepted")
        rows = sorted(old + keep, key=lambda l: l.split(" ")[1:3])
        ACKS.write_text("\n".join(header + rows) + "\n")
        committed = True
    finally:
        if not committed:
            if existed:
                ACKS.write_text(before)
            elif ACKS.exists():
                ACKS.unlink()
    print(f"accepted {len(keep)} row(s)")


def check(base):
    run = subprocess.run(["git", "diff", base, "--", ACKS.name], cwd=ROOT,
                         capture_output=True, text=True)
    if run.returncode != 0:
        fail(f"git diff {base} failed: {run.stderr.strip()}")
    bad = []
    for line in run.stdout.splitlines():
        if line.startswith("+ack "):
            problem = reason_problem(reason_of(line[1:]))
            if problem:
                bad.append(f"  {line[1:]}\n    -> {problem}")
    if bad:
        fail("acks added since " + base + " need a better reason:\n" + "\n".join(bad))


def main(argv):
    if len(argv) == 3 and argv[1] == "--check":
        return check(argv[2])
    if len(argv) != 4:
        fail('usage: just ack KIND PATH "REASON"')
    accept(argv[1], argv[2].removeprefix("./"), argv[3])


if __name__ == "__main__":
    main(sys.argv)

#!/usr/bin/env python3
"""ripwire-first: one pre-tool hook for every agent (see AGENTS.md).

AGENTS.md: run ripwire before you search with grep, rg, find, git grep,
or ls -R. This hook blocks such a shell command until a ripwire command
ran in the same session. It sees every shell command, so it records the
ripwire runs itself: no transcript, and no state that differs by agent.

Input: the agent's hook JSON on stdin. The command is in
tool_input.command (Claude Code, Codex, Gemini CLI, the OpenCode plugin)
or in command (Cursor). Other tools, and input it cannot read, pass.

Output: exit 0 allows. Exit 2 blocks, with the reason on stderr.
--format=cursor prints Cursor's JSON on stdout instead, and exits 0.

A search that reads a pipe (cmd | grep x) filters output, not the code,
so it passes. Heredoc text (an ap.py batch) is not a command.
"""
import hashlib
import json
import os
import re
import shlex
import sys
import tempfile

SEARCH = {"grep", "egrep", "fgrep", "rg", "find"}
WRAPPERS = {"sudo", "env", "time", "nice", "command", "exec", "xargs"}
WRAPPER_OPTS = {
    "env": {"-u", "--unset", "-C", "--chdir", "-S", "--split-string"},
    "sudo": {"-u", "-g", "-C", "-D", "-h", "-p", "-r", "-t", "-T", "-U"},
    "nice": {"-n", "--adjustment"},
    "xargs": {"-I", "-L", "-n", "-P", "-d", "-E", "-s", "-a"},
    "time": {"-f", "-o"},
}
GIT_OPTS_WITH_ARG = {"-C", "-c", "--git-dir", "--work-tree", "--namespace", "--config-env"}
SHELL_TOOL = re.compile(r"bash|shell|exec", re.I)
HEREDOC = re.compile(r"<<-?\s*(['\"]?)([A-Za-z_][A-Za-z0-9_]*)\1")
CMD_SEPS = {";", "&&", "||", "\n", "(", ")", "`"}
REASON = (
    "ripwire-first: run ripwire for this question before you search "
    "(AGENTS.md): ripwire . --for=\"<task>\" or ripwire . "
    "--recall=\"<topic>\". If ripwire does not answer it, search again, "
    "and say so in your report."
)


def strip_heredocs(cmd):
    """Drop the body of each heredoc: it is text, not a command."""
    out, tags = [], []
    for line in cmd.split("\n"):
        if tags:
            if line.strip() == tags[0]:
                tags.pop(0)
            continue
        out.append(line)
        tags.extend(m.group(2) for m in HEREDOC.finditer(line))
    return "\n".join(out)


def skip_flags(w, takes_arg):
    while w and w[0].startswith("-"):
        opt = w.pop(0)
        if opt == "--":
            return
        if opt in takes_arg and w:
            w.pop(0)


def unwrap(tokens):
    """Drop leading env assignments and wrapper commands/flags."""
    w = list(tokens)
    is_xargs = bool(w) and os.path.basename(w[0]) == "xargs"
    while w:
        if re.match(r"^\w+=", w[0]):
            w.pop(0)
            continue
        base = os.path.basename(w[0])
        if base not in WRAPPERS:
            break
        w.pop(0)
        skip_flags(w, WRAPPER_OPTS.get(base, set()))
    return w, is_xargs


def tokenize(cmd):
    """Shell-aware tokenization preserving quoted strings."""
    cleaned = strip_heredocs(cmd)
    lex = shlex.shlex(cleaned, posix=True, punctuation_chars=";&|()\n`")
    lex.whitespace = " \t\r"
    lex.whitespace_split = False
    try:
        return list(lex)
    except ValueError:
        return cleaned.split()


def split_commands(tokens):
    """Split shell tokens into (tokens, reads_a_pipe) chunks."""
    cur, piped = [], False
    for tok in tokens:
        if tok == "|" or tok in CMD_SEPS:
            if cur:
                yield cur, piped
                cur = []
            piped = tok == "|"
            continue
        cur.append(tok)
    if cur:
        yield cur, piped


def names(cmd):
    """Yield (words, reads_a_pipe) for each simple command in cmd."""
    for chunk, piped in split_commands(tokenize(cmd)):
        w, is_xargs = unwrap(chunk)
        if w:
            yield w, piped and not is_xargs


def git_subcommand(args):
    """Return the git subcommand, skipping global options and their operands."""
    i = 0
    while i < len(args):
        tok = args[i]
        if tok == "--":
            return args[i + 1] if i + 1 < len(args) else ""
        if tok.startswith("-"):
            i += 2 if tok in GIT_OPTS_WITH_ARG else 1
            continue
        return tok
    return ""


def searches(w):
    name = os.path.basename(w[0])
    if name in SEARCH:
        return True
    if name == "git":
        return git_subcommand(w[1:]) == "grep"
    if name == "ls":
        return "--recursive" in w or any(
            re.match(r"^-[A-Za-z]*R", t) for t in w[1:])
    return False


def repo_root(cwd):
    """Walk up from cwd to find the git repo root, or fall back to cwd."""
    cur = os.path.realpath(cwd) if os.path.exists(cwd) else cwd
    probe = cur
    while True:
        if os.path.exists(os.path.join(probe, ".git")):
            return probe
        parent = os.path.dirname(probe)
        if parent == probe:
            return cur
        probe = parent


def stamp_path(data):
    """One stamp file per repo and session, in the temp folder."""
    cwd = repo_root(data.get("cwd") or os.getcwd())
    session = (data.get("session_id") or data.get("conversation_id")
               or data.get("sessionId") or "")
    key = hashlib.sha256(f"{cwd}\0{session}".encode()).hexdigest()[:16]
    base = os.environ.get("RIPWIRE_FIRST_STATE") or os.path.join(
        tempfile.gettempdir(), "ripwire-first")
    return os.path.join(base, key)


def command_of(data):
    tool = str(data.get("tool_name") or "")
    if tool and not SHELL_TOOL.search(tool):
        return None
    ti = data.get("tool_input")
    cmd = ti.get("command") if isinstance(ti, dict) else None
    cmd = cmd or data.get("command")
    return cmd if isinstance(cmd, str) else None


def decide(data):
    """Return None to allow, or the reason to block."""
    cmd = command_of(data)
    if cmd is None:
        return None
    stamp = stamp_path(data)
    found = list(names(cmd))
    if len(found) == 1 and os.path.basename(found[0][0][0]) == "ripwire" and not found[0][1]:
        os.makedirs(os.path.dirname(stamp), exist_ok=True)
        open(stamp, "a").close()
        return None
    if os.path.exists(stamp):
        return None
    if any(searches(w) and not piped for w, piped in found):
        return REASON
    return None


def main(argv):
    cursor = "--format=cursor" in argv
    try:
        data = json.load(sys.stdin)
    except ValueError:
        data = {}
    reason = decide(data) if isinstance(data, dict) else None
    if cursor:
        out = {"permission": "deny" if reason else "allow"}
        if reason:
            out.update(user_message=reason, agent_message=reason)
        print(json.dumps(out))
        return 0
    if reason:
        print(reason, file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))

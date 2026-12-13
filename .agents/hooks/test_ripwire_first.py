"""Tests for ripwire-first.py: python3 .agents/hooks/test_ripwire_first.py"""
import json
import os
import subprocess
import sys
import tempfile
import unittest

HOOK = os.path.join(os.path.dirname(os.path.abspath(__file__)),
                    "ripwire-first.py")


def run(payload, *args, state):
    env = dict(os.environ, RIPWIRE_FIRST_STATE=state)
    return subprocess.run([sys.executable, HOOK, *args], input=payload,
                          capture_output=True, text=True, env=env)


def claude(cmd, session="s1", tool="Bash", cwd="/repo"):
    return json.dumps({"session_id": session, "cwd": cwd,
                       "tool_name": tool, "tool_input": {"command": cmd}})


class RipwireFirst(unittest.TestCase):
    def setUp(self):
        self.state = tempfile.mkdtemp()

    def rc(self, payload, *args):
        return run(payload, *args, state=self.state).returncode

    def test_search_blocked_before_ripwire(self):
        for cmd in ["grep -rn foo .", "rg foo", "find . -name x",
                    "git grep foo", "git --no-pager grep foo",
                    "git -C internal grep foo", "ls -laR",
                    "cd x && grep foo f", "echo $(rg foo)",
                    "FOO=1 grep x f", "env -u UNUSED rg foo",
                    "sudo -u root find /", "ls | xargs grep foo",
                    "sudo -n find /", "rg x; ripwire . --for=x"]:
            with self.subTest(cmd=cmd):
                self.assertEqual(self.rc(claude(cmd)), 2)

    def test_other_commands_pass(self):
        for cmd in ["just lint", "go test ./...", "just lint | grep gating",
                    "ls -la", "git log --oneline", "git -C dir log",
                    "echo grep", 'echo "a; rg foo"',
                    "ap.py <<'YML'\n- find: {paths: src}\ngrep x\nYML"]:
            with self.subTest(cmd=cmd):
                self.assertEqual(self.rc(claude(cmd)), 0)

    def test_chained_ripwire_does_not_unlock(self):
        self.assertEqual(self.rc(claude("false && ripwire . --for=x")), 0)
        self.assertEqual(self.rc(claude("rg foo")), 2)

    def test_unlock_persists_across_repo_subdirs(self):
        with tempfile.TemporaryDirectory() as root:
            os.mkdir(os.path.join(root, ".git"))
            sub = os.path.join(root, "sub", "dir")
            os.makedirs(sub)
            self.assertEqual(self.rc(claude("ripwire . --for=x", cwd=root)), 0)
            self.assertEqual(self.rc(claude("rg foo", cwd=sub)), 0)

    def test_ripwire_unlocks_the_session_only(self):
        self.assertEqual(self.rc(claude("ripwire . --for=x")), 0)
        self.assertEqual(self.rc(claude("rg foo")), 0)
        self.assertEqual(self.rc(claude("rg foo", session="s2")), 2)

    def test_reason_on_stderr(self):
        r = run(claude("rg foo"), state=self.state)
        self.assertIn("ripwire . --for=", r.stderr)

    def test_other_tools_and_bad_input_pass(self):
        read = json.dumps({"tool_name": "Read",
                           "tool_input": {"command": "rg x"}})
        for payload in [read, "not json", "[]", "{}"]:
            with self.subTest(payload=payload):
                self.assertEqual(self.rc(payload), 0)

    def test_gemini_and_opencode_shapes(self):
        for tool in ["run_shell_command", "bash", "shell"]:
            with self.subTest(tool=tool):
                self.assertEqual(self.rc(claude("rg x", tool=tool)), 2)

    def test_cursor_json(self):
        p = json.dumps({"conversation_id": "c1", "cwd": "/repo",
                        "command": "grep -r x ."})
        r = run(p, "--format=cursor", state=self.state)
        self.assertEqual(r.returncode, 0)
        self.assertEqual(json.loads(r.stdout)["permission"], "deny")
        p = json.dumps({"conversation_id": "c1", "command": "just lint"})
        r = run(p, "--format=cursor", state=self.state)
        self.assertEqual(json.loads(r.stdout), {"permission": "allow"})


if __name__ == "__main__":
    unittest.main()

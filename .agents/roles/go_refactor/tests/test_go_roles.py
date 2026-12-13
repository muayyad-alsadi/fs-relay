"""Fast unit tests for Go refactor and restructure role helpers."""

from __future__ import annotations

import importlib.util
import tempfile
import unittest
from pathlib import Path
from types import ModuleType

ROLES_DIR = Path(__file__).resolve().parents[2]


def _load(name: str, rel: str) -> ModuleType:
    spec = importlib.util.spec_from_file_location(name, ROLES_DIR / rel)
    if spec is None or spec.loader is None:
        raise RuntimeError(f"cannot load {rel}")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


go_refactor = _load("go_refactor", "go_refactor/files/go_refactor.py")
go_restructure = _load("go_restructure", "go_restructure/files/go_restructure.py")


class GoRefactorTests(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory(suffix="_go_refactor")
        self.root = Path(self._tmp.name)
        (self.root / "go.mod").write_text("module example.com/demo\n\ngo 1.24\n")
        (self.root / "main.go").write_text(
            "package demo\n\n"
            "type Config struct {\n"
            "\tHost string\n"
            "}\n\n"
            "func oldAdd(a, b int) int {\n"
            "\tsum := a + b\n"
            "\treturn sum\n"
            "}\n\n"
            "func withUnused(x, unused int) int {\n"
            "\treturn x * 2\n"
            "}\n\n"
            "func caller() int {\n"
            "\treturn oldAdd(1, 2) + withUnused(3, 99)\n"
            "}\n"
        )

    def tearDown(self) -> None:
        self._tmp.cleanup()

    def test_rename_local_func_and_field(self) -> None:
        req = {
            "root": str(self.root),
            "op": "rename",
            "path": "main.go",
            "symbol": "oldAdd:sum",
            "to": "total",
        }
        self.assertTrue(go_refactor.run({**req, "check": True})["changed"])
        self.assertIn("sum := a + b", (self.root / "main.go").read_text())

        self.assertTrue(go_refactor.run(req)["changed"])
        self.assertIn("total := a + b", (self.root / "main.go").read_text())
        self.assertFalse(go_refactor.run(req)["changed"])

        self.assertTrue(
            go_refactor.run(
                {
                    "root": str(self.root),
                    "op": "rename",
                    "path": "main.go",
                    "symbol": "oldAdd",
                    "to": "addNums",
                }
            )["changed"]
        )
        src = (self.root / "main.go").read_text()
        self.assertIn("func addNums(a, b int) int", src)
        self.assertIn("return addNums(1, 2)", src)

        self.assertTrue(
            go_refactor.run(
                {
                    "root": str(self.root),
                    "op": "rename",
                    "path": "main.go",
                    "symbol": "Config.Host",
                    "to": "Addr",
                }
            )["changed"]
        )
        self.assertIn("Addr string", (self.root / "main.go").read_text())

    def test_extract_function_with_byte_range(self) -> None:
        req = {
            "root": str(self.root),
            "op": "extract",
            "path": "main.go",
            "lines": "8-8",
            "to": "computeSum",
        }
        self.assertTrue(go_refactor.run({**req, "check": True})["changed"])
        self.assertTrue(go_refactor.run(req)["changed"])
        self.assertIn("func computeSum(", (self.root / "main.go").read_text())
        self.assertFalse(go_refactor.run(req)["changed"])

    def test_extract_var_with_expr(self) -> None:
        req = {
            "root": str(self.root),
            "op": "extract_var",
            "path": "main.go",
            "lines": "13",
            "expr": "x * 2",
        }
        self.assertTrue(go_refactor.run({**req, "check": True})["changed"])
        self.assertTrue(go_refactor.run(req)["changed"])
        src = (self.root / "main.go").read_text()
        self.assertIn(":= x * 2", src)

    def test_remove_unused_param_and_idempotency(self) -> None:
        req = {
            "root": str(self.root),
            "op": "remove_unused_param",
            "path": "main.go",
            "symbol": "withUnused:unused",
        }
        self.assertTrue(go_refactor.run(req)["changed"])
        src = (self.root / "main.go").read_text()
        self.assertIn("func withUnused(x int) int", src)
        self.assertIn("withUnused(3)", src)
        self.assertFalse(go_refactor.run(req)["changed"])

    def test_gofmt_and_rf_restructure(self) -> None:
        (self.root / "pat.go").write_text(
            "package demo\n\n"
            "import \"fmt\"\n\n"
            "func box(v interface{}) any {\n"
            "\treturn v\n"
            "}\n\n"
            "func wrap(err error) error {\n"
            "\treturn fmt.Errorf(\"fail: %v\", err)\n"
            "}\n"
        )
        greq = {
            "root": str(self.root),
            "pattern": "interface{}",
            "goal": "any",
            "paths": ["pat.go"],
        }
        self.assertTrue(go_restructure.run({**greq, "check": True})["changed"])
        self.assertIn("interface{}", (self.root / "pat.go").read_text())
        self.assertTrue(go_restructure.run(greq)["changed"])
        self.assertIn("func box(v any) any", (self.root / "pat.go").read_text())
        self.assertFalse(go_restructure.run(greq)["changed"])

        rf_req = {
            "root": str(self.root),
            "script": 'ex { import "fmt"; var err error; fmt.Errorf("fail: %v", err) -> fmt.Errorf("fail: %w", err) }',
        }
        self.assertTrue(go_restructure.run(rf_req)["changed"])
        self.assertIn('fmt.Errorf("fail: %w", err)', (self.root / "pat.go").read_text())
        self.assertFalse(go_restructure.run(rf_req)["changed"])


if __name__ == "__main__":
    unittest.main()

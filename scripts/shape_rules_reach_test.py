"""dependency_interface_members over a fixture module whose requirements are local replaces.

Run: python3 -m unittest discover -s scripts -p '*_test.py'
"""

import os
import pathlib
import tempfile
import unittest
from unittest import mock

import shape_rules_reach

DEPS = {
    "github.com/cplieger/fixture": "Kept",
    "go.escarcelle.dev/ssrf": "Allowed",
    "go.escarcelle.dev.evil/x": "Lookalike",
    "github.com/cplieger-evil/x": "Squatted",
}


def write_fixture(root):
    lines = ["module example.com/app", "", "go 1.24", ""]
    for i, (mod, method) in enumerate(DEPS.items()):
        d = root / f"dep{i}"
        d.mkdir()
        (d / "go.mod").write_text(f"module {mod}\n\ngo 1.24\n")
        (d / "dep.go").write_text(f"package dep\n\ntype I interface {{\n\t{method}()\n}}\n")
        lines.append(f"require {mod} v0.0.0")
        lines.append(f"replace {mod} => ./dep{i}")
    (root / "go.mod").write_text("\n".join(lines) + "\n")
    (root / "main.go").write_text("package main\n\nfunc main() {}\n")


class DependencyInterfaceMembers(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = pathlib.Path(tmp.name)
        write_fixture(root)
        env = mock.patch.dict(
            os.environ, {"GOWORK": "off", "GOFLAGS": "-mod=mod", "GOTOOLCHAIN": "local"}
        )
        env.start()
        self.addCleanup(env.stop)
        with mock.patch.object(shape_rules_reach, "ROOT", root):
            self.names = shape_rules_reach.dependency_interface_members()

    def test_first_party_hosts_count(self):
        self.assertIn("Kept", self.names)
        self.assertIn("Allowed", self.names)

    def test_lookalike_hosts_do_not(self):
        self.assertNotIn("Lookalike", self.names)
        self.assertNotIn("Squatted", self.names)


if __name__ == "__main__":
    unittest.main()

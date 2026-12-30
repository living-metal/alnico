import tempfile
import unittest
from pathlib import Path

import compatibility
import release
import restart
from test_restart import passing_matrix


class PolicyTest(unittest.TestCase):
    def test_routes(self):
        self.assertEqual(release.policy("push", "tag", "v1.0.0-rc.1"), ("rc", "full"))
        self.assertEqual(release.policy("push", "tag", "v1.10.0"), ("stable", "full"))
        for ref_type in ("branch", "tag"):
            self.assertEqual(release.policy("workflow_dispatch", ref_type, "v1.0.0"), ("snapshot", "full"))
        self.assertEqual(release.policy("pull_request", "branch", "main"), ("snapshot", "subset"))
        self.assertEqual(release.policy("push", "branch", "main"), ("snapshot", "full"))
        self.assertEqual(release.policy("push", "branch", "epic/v1.0.0-rc.1"), ("snapshot", "full"))
        self.assertEqual(release.policy("push", "branch", "epic/other"), ("snapshot", "subset"))
        for tag in ("snapshot", "v1", "1.0.0", "v1.0.0-rc.0", "v1.0.0-rc.01", "v1.0.0-rc1",
                    "v01.2.3", "v1.0.0-alpha", "v1.0.0-rc.1+test", "v1.0.0\n"):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                release.policy("push", "tag", tag)

    def test_migration_gate(self):
        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaises(FileNotFoundError):
                release.verify(Path(tmp), "head")
        checks = dict.fromkeys(compatibility.CHECKS, "pass")
        report = dict(commit="head", previous=compatibility.PREVIOUS, checks=checks)
        compatibility.validate_compatibility(report, "head")
        with self.assertRaises(ValueError):
            compatibility.validate_compatibility(report, "another")
        checks["upgrade"] = "fail"
        with self.assertRaises(ValueError):
            compatibility.validate_compatibility(report, "head")
        del checks["upgrade"]
        with self.assertRaises(ValueError):
            compatibility.validate_compatibility(report, "head")

    def test_package_stages_only_verified_bytes(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            stage = folder / "stage"
            stage.mkdir()
            matrix = restart.encode(passing_matrix()) + b"\n"
            (folder / "restart.json").write_bytes(matrix)
            checks = dict.fromkeys(compatibility.CHECKS, "pass")
            report = restart.encode(dict(commit="head", previous=compatibility.PREVIOUS, checks=checks))
            (folder / "compatibility.json").write_bytes(report)
            with self.assertRaises(ValueError):
                release.verify(folder, "other", stage)
            self.assertEqual(list(stage.iterdir()), [])
            release.verify(folder, "head", stage)
            (folder / "restart.json").write_bytes(b"{}")
            self.assertEqual((stage / "restart.json").read_bytes(), matrix)
            self.assertEqual((stage / "compatibility.json").read_bytes(), report)

    def test_redaction(self):
        for data in (b"error: page-100", b"rk_test_rehearsal", b"postgres://app", b"local_matrix"):
            with self.assertRaises(ValueError):
                restart.check_public(data)


if __name__ == "__main__":
    unittest.main()

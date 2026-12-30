import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import restart as r


def passing_matrix():
    results = [dict(point=point, page=page, case=f"{point}_{page:03}", verdict="pass",
                    seconds=1, duplicates=0, uncovered=r.COVERAGE[1:])
               for point, page in [("clean", 0)] + r.cases(True)]
    return dict(commit="head", seed=17, pages=100, records=10000, results=results)


class ComparisonTest(unittest.TestCase):
    def test_corrupt_evidence(self):
        with tempfile.TemporaryDirectory() as folder:
            expected = r.generate(Path(folder), r.SIZE)
        plan = dict(plan_id="run", digest="review")
        report = r.expected_report(plan, r.SIZE)
        rows = [dict(value, observation_id=f"obs_{i}") for i, value in enumerate(expected.values())]
        r.compare({}, plan, expected, report, rows)
        for broken in (rows[:-1], rows + rows[:1], [rows[0]] + rows[:-1]):
            with self.assertRaises(ValueError):
                r.compare({}, plan, expected, report, broken)
        for key, value in dict(scope=dict(r.QUERY["scope"], tenant_id="other"), amount_minor=99,
                               sale_id="other", revision="other", currency="EUR", provider_event_id="evt",
                               observation_id="obs_1").items():
            with self.subTest(key=key), self.assertRaises(ValueError):
                r.compare({}, plan, expected, report, [dict(rows[0], **{key: value})] + rows[1:])
        for changes in (dict(amount_minor=float(rows[0]["amount_minor"])), dict(observation_id=True),
                        dict(observation_id=" ")):
            with self.subTest(changes=changes), self.assertRaises(ValueError):
                r.compare({}, plan, expected, report, [dict(rows[0], **changes)] + rows[1:])
        for key, value in dict(coverage=r.COVERAGE[:1], imports=0, deliveries=1, checkpoint=0,
                               repeats=1, traversal_complete=1, inventory_counts={"initial": 100.0}).items():
            with self.subTest(key=key), self.assertRaises(ValueError):
                r.compare({}, plan, expected, dict(report, **{key: value}), rows)

    def test_manifest_requires_a_boolean(self):
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp)
            report = r.encode(dict(coverage=r.COVERAGE))
            (out / "report.json").write_bytes(report)
            (out / "observations.json").write_bytes(b"[]")
            manifest = dict(schema_version="evidence/1", connector="synthetic-refunds/1", query=r.QUERY,
                            run_id="run", partial=1, coverage=r.COVERAGE,
                            sha256={"report.json": r.sha(report), "observations.json": r.sha(b"[]")})
            (out / "manifest.json").write_bytes(r.encode(manifest))
            with patch.object(r, "run", return_value=report), self.assertRaisesRegex(ValueError, "manifest"):
                r.export(out, {}, dict(plan_id="run"), out)

    def test_incomplete_gate(self):
        report = passing_matrix()
        results = report["results"]
        self.assertEqual(len(results), 201)
        r.validate_matrix(report, "head", True)
        with self.assertRaises(ValueError):
            r.validate_matrix(report, "another", True)
        for changes in (dict(page=False), dict(duplicates=False), dict(seconds=True)):
            damaged = [dict(results[0], **changes)] + results[1:]
            with self.subTest(changes=changes), self.assertRaises(ValueError):
                r.validate_matrix(dict(report, results=damaged), "head", True)
        for damaged in (results[1:], results[:-1], results[:-1] + results[:1],
                        results[1:] + [dict(results[0], verdict="fail")]):
            with self.assertRaises(ValueError):
                r.validate_matrix(dict(report, results=damaged), "head", True)

    def test_failed_rerun_cannot_leave_passing_evidence(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(r, "ROOT", Path(tmp)):
            target = Path(tmp) / "dist/evidence/restart.json"
            target.parent.mkdir(parents=True)
            target.write_bytes(b"old")
            with patch.object(r, "run", side_effect=[b"head", b" M file"]), patch.dict(r.os.environ, GITHUB_SHA="head"):
                with self.assertRaisesRegex(ValueError, "clean checkout"), r.evidence_file("restart"):
                    self.fail("started from a dirty checkout")
            self.assertFalse(target.exists())
            with patch.object(r, "candidate_head", side_effect=["head", "new"]):
                with self.assertRaisesRegex(ValueError, "checkout changed"):
                    with r.evidence_file("restart") as (partial, commit):
                        partial.write_bytes(commit.encode())
            self.assertFalse(target.exists())
            self.assertEqual(partial.read_bytes(), b"head")


if __name__ == "__main__":
    unittest.main()

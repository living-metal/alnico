import tempfile
import unittest
from pathlib import Path

import restart as r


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
        for key, value in dict(coverage=r.COVERAGE[:1], imports=0, deliveries=1, checkpoint=0,
                               repeats=1, traversal_complete=False).items():
            with self.subTest(key=key), self.assertRaises(ValueError):
                r.compare({}, plan, expected, dict(report, **{key: value}), rows)

    def test_incomplete_gate(self):
        results = [dict(point=point, page=page, case=f"{point}_{page:03}", verdict="pass",
                        seconds=1, duplicates=0, uncovered=r.COVERAGE[1:])
                   for point, page in [("clean", 0)] + r.cases(True)]
        report = dict(commit="head", seed=17, pages=100, records=10000, results=results)
        self.assertEqual(len(results), 201)
        r.validate_matrix(report, "head", True)
        with self.assertRaises(ValueError):
            r.validate_matrix(report, "another", True)
        for damaged in (results[1:], results[:-1], results[:-1] + results[:1],
                        results[1:] + [dict(results[0], verdict="fail")]):
            with self.assertRaises(ValueError):
                r.validate_matrix(dict(report, results=damaged), "head", True)


if __name__ == "__main__":
    unittest.main()

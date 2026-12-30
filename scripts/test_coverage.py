import unittest

import coverage


SAMPLE = """mode: atomic
github.com/living-metal/alnico/internal/contract/contract.go:10.1,15.2 4 1
github.com/living-metal/alnico/internal/contract/contract.go:20.1,22.2 1 0
github.com/living-metal/alnico/internal/inventory/inventory.go:10.1,15.2 5 2
"""


class CoverageTest(unittest.TestCase):
    def test_parse_and_format(self):
        pkgs = coverage.parse_profile(SAMPLE)
        self.assertEqual(pkgs, {
            "internal/contract": [4, 5],
            "internal/inventory": [5, 5],
        })
        md = coverage.format_markdown(pkgs)
        self.assertIn("| `internal/contract` | 80.0% | 4 / 5 |", md)
        self.assertIn("| `internal/inventory` | 100.0% | 5 / 5 |", md)
        self.assertIn("| **Total** | **90.0%** | **9 / 10** |", md)

    def test_merges_duplicate_blocks(self):
        merged = SAMPLE + "github.com/living-metal/alnico/internal/contract/contract.go:20.1,22.2 1 3\n"
        pkgs = coverage.parse_profile(merged)
        self.assertEqual(pkgs["internal/contract"], [5, 5])

    def test_rejects_invalid_profile(self):
        with self.assertRaises(ValueError):
            coverage.parse_profile("")
        with self.assertRaises(ValueError):
            coverage.format_markdown({})


if __name__ == "__main__":
    unittest.main()

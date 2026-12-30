"""Summarize Go statement coverage by package for CI logs and job summaries."""

import os
import subprocess
import sys
from collections import defaultdict
from pathlib import Path

MODULE = "github.com/living-metal/alnico/"


def parse_profile(text):
    """Aggregate covered and total statements per package from a Go coverprofile."""
    blocks = {}
    lines = text.splitlines()
    if not lines or not lines[0].startswith("mode:"):
        raise ValueError("expected Go coverage profile header")
    for line in lines[1:]:
        if not line.strip():
            continue
        loc, stmts_s, count_s = line.rsplit(" ", 2)
        stmts = int(stmts_s)
        count = int(count_s)
        prev_stmts, prev_count = blocks.get(loc, (stmts, 0))
        blocks[loc] = (prev_stmts, prev_count + count)

    packages = defaultdict(lambda: [0, 0])
    for loc, (stmts, count) in blocks.items():
        file_path = loc.split(":", 1)[0]
        pkg = file_path.rsplit("/", 1)[0]
        if pkg.startswith(MODULE):
            pkg = pkg[len(MODULE):]
        packages[pkg][1] += stmts
        if count > 0:
            packages[pkg][0] += stmts
    return dict(packages)


def format_markdown(packages):
    """Render a Markdown table sorted by package name, followed by total."""
    total_cov = sum(cov for cov, _ in packages.values())
    total_all = sum(all_s for _, all_s in packages.values())
    if total_all == 0:
        raise ValueError("coverage profile contains zero statements")

    rows = [
        "## Go Statement Coverage",
        "",
        "| Package | Coverage | Covered / Statements |",
        "|---|---:|---:|",
    ]
    for pkg in sorted(packages):
        cov, all_s = packages[pkg]
        pct = 100.0 * cov / all_s if all_s else 0.0
        rows.append(f"| `{pkg}` | {pct:.1f}% | {cov} / {all_s} |")
    total_pct = 100.0 * total_cov / total_all
    rows.append(f"| **Total** | **{total_pct:.1f}%** | **{total_cov} / {total_all}** |")
    return "\n".join(rows) + "\n"


def main(args):
    if len(args) != 2:
        sys.exit("usage: coverage.py <coverprofile> <summary.md>")
    profile = Path(args[0])
    summary_path = Path(args[1])
    markdown = format_markdown(parse_profile(profile.read_text(encoding="utf-8")))
    summary_path.parent.mkdir(parents=True, exist_ok=True)
    summary_path.write_text(markdown, encoding="utf-8")
    sys.stdout.write(markdown)
    gh_summary = os.environ.get("GITHUB_STEP_SUMMARY")
    if gh_summary:
        with Path(gh_summary).open("a", encoding="utf-8") as handle:
            handle.write("\n" + markdown)
    html_path = profile.with_suffix(".html")
    subprocess.run(["go", "tool", "cover", f"-html={profile}", "-o", str(html_path)], check=True)


if __name__ == "__main__":
    main(sys.argv[1:])

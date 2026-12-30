"""Offline release policy. Only CI's tag-push job can create a draft."""

import json
import os
import re
import sys

from compatibility import validate_compatibility
from restart import ROOT, require, run, validate_matrix

NUMBER = r"(?:0|[1-9][0-9]*)"
TAG = re.compile(rf"v{NUMBER}\.{NUMBER}\.{NUMBER}(-rc\.[1-9][0-9]*)?")


def tag_kind(name):
    match = TAG.fullmatch(name)
    require(match, "expected a vX.Y.Z or vX.Y.Z-rc.N tag")
    return "rc" if match[1] else "stable"


def policy(event, ref_type, name):
    if event == "push" and ref_type == "tag":
        return tag_kind(name), "full"
    if event == "workflow_dispatch" or (event == "push" and name.startswith("epic/v") and "-rc." in name):
        return "snapshot", "full"
    return "snapshot", "subset"


def verify(folder, commit):
    validate_matrix(json.loads((folder / "restart.json").read_bytes()), commit, True)
    validate_compatibility(json.loads((folder / "compatibility.json").read_bytes()), commit)


def check():
    head = run("git", "rev-parse", "HEAD").decode().strip()
    require(head == os.getenv("GITHUB_SHA", head), "checkout differs from workflow commit")
    require(not run("git", "status", "--porcelain"), "candidate requires a clean checkout")
    verify(ROOT / "dist/evidence", head)


if __name__ == "__main__":
    if sys.argv[1:] == ["policy"]:
        kind, mode = policy(os.environ["GITHUB_EVENT_NAME"], os.environ["GITHUB_REF_TYPE"],
                            os.environ["GITHUB_REF_NAME"])
        print(f"kind={kind}\nmode={mode}")
    elif sys.argv[1:] == ["verify"]:
        check()
    elif len(sys.argv) == 3 and sys.argv[1] == "package":
        if sys.argv[2] != "snapshot":
            tag_kind(sys.argv[2])
            check()
    else:
        sys.exit("expected policy, verify or package VERSION")

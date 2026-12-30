"""Offline release policy. Only CI's tag-push job can create a draft."""

import json
import os
import re
import sys
from pathlib import Path

from compatibility import validate_compatibility
from restart import ROOT, candidate_head, head, require, validate_matrix

NUMBER = r"(?:0|[1-9][0-9]*)"
TAG = re.compile(rf"v{NUMBER}\.{NUMBER}\.{NUMBER}(-rc\.[1-9][0-9]*)?")


def tag_kind(name):
    match = TAG.fullmatch(name)
    require(match, "expected a vX.Y.Z or vX.Y.Z-rc.N tag")
    return "rc" if match[1] else "stable"


def policy(event, ref_type, name):
    if event == "push" and ref_type == "tag":
        return tag_kind(name), "full"
    if event == "workflow_dispatch" or (
        event == "push" and (name == "main" or (name.startswith("epic/v") and "-rc." in name))
    ):
        return "snapshot", "full"
    return "snapshot", "subset"


def verify(folder, commit, stage=None):
    matrix = (folder / "restart.json").read_bytes()
    compatibility = (folder / "compatibility.json").read_bytes()
    validate_matrix(json.loads(matrix), commit, True)
    validate_compatibility(json.loads(compatibility), commit)
    if stage is not None:
        (stage / "restart.json").write_bytes(matrix)
        (stage / "compatibility.json").write_bytes(compatibility)


if __name__ == "__main__":
    if sys.argv[1:] == ["policy"]:
        kind, mode = policy(os.environ["GITHUB_EVENT_NAME"], os.environ["GITHUB_REF_TYPE"],
                            os.environ["GITHUB_REF_NAME"])
        print(f"kind={kind}\nmode={mode}")
    elif sys.argv[1:] == ["verify"]:
        verify(ROOT / "dist/evidence", candidate_head())
    elif len(sys.argv) == 4 and sys.argv[1] == "package":
        if sys.argv[2] == "snapshot":
            print(head())
        else:
            tag_kind(sys.argv[2])
            commit = candidate_head()
            verify(ROOT / "dist/evidence", commit, Path(sys.argv[3]))
            print(commit)
    else:
        sys.exit("expected policy, verify or package VERSION STAGE")

"""Exercise an actual schema-001 client and its readers against the candidate."""

import json
import shutil
import tempfile
from pathlib import Path

from restart import (ROOT, SIZE, build, check_progress, check_public, cluster, compare,
                     encode, export, generate, interrupt, preview, require, run, sha)

PREVIOUS = "ec29fdead1dc7d24ef9028229493e44cfb6f3519"
CHECKS = {"install", "paused", "upgrade", "backup_restore", "plan_version", "connector",
          "resume", "previous_reader", "redaction"}


def validate_compatibility(report, commit):
    require(report["commit"] == commit and report["previous"] == PREVIOUS, "wrong compatibility build")
    require(report["checks"] == dict.fromkeys(CHECKS, "pass"), "incomplete compatibility rehearsal")


def rehearse(folder, db, checks):
    old = folder / "previous"
    old.mkdir()
    run("tar", "-xf", "-", "-C", old, data=run("git", "archive", PREVIOUS))
    helper = Path("internal/syncer/interruption_test.go")
    shutil.copyfile(ROOT / helper, old / helper)
    build(old, old)
    build(folder)
    expected = generate(old, 2 * SIZE)
    db.sql("fresh", (old / "db/001_recovery.sql").read_text())
    env = db.env("fresh")
    plan = preview(old, env)
    checks["install"] = "pass"
    require(plan["version"] == "plan/1", "expected legacy plan")
    interrupt(old, env, "after", 1)
    check_progress(db, "fresh", 1)
    require(db.sql("fresh", "SELECT cursor FROM alnico.pages") == "page-100", "missing cursor")
    paused = export(old, env, plan, old / "paused")
    checks["paused"] = "pass"
    for name in ("visible.json", "plan.json"):
        shutil.copyfile(old / name, folder / name)
    db.sql("fresh", (ROOT / "db/002_cursor_expiry.sql").read_text())
    require(export(folder, env, plan, folder / "upgraded") == paused, "upgrade changed evidence")
    checks["upgrade"] = "pass"

    backup = run("docker", "exec", db.container, "pg_dump", "-U", "postgres", "-Fc", "fresh")
    db.sql("postgres", "CREATE DATABASE restored")
    run("docker", "exec", "-i", db.container, "pg_restore", "-U", "postgres",
        "--exit-on-error", "-d", "restored", data=backup)
    restored = db.env("restored")
    require(export(folder, restored, plan, folder / "recovered") == paused, "restore changed evidence")
    checks["backup_restore"] = "pass"

    # Recompute approval so these fail on compatibility, not a bad checksum.
    for key, value in (("version", "plan/999"), ("connector", "synthetic-refunds/999")):
        bad = dict(plan, digest="")
        bad[key] = value
        bad["digest"] = sha(encode(bad))
        (folder / "bad.json").write_bytes(encode(bad))
        run("./alnico", "sync", "--provider-dir", ".", "--apply", "bad.json",
            "--expect-digest", bad["digest"], env=env, cwd=folder, code=2, diagnostic=b"stale plan")
        check_progress(db, "fresh", 1)
        checks["plan_version" if key == "version" else key] = "pass"

    for name in ("fresh", "restored"):
        target = db.env(name)
        report = run("./alnico", "sync", "--provider-dir", ".", "--resume", plan["plan_id"],
                     "--plan", "plan.json", cwd=folder, env=target, code=3)
        check_progress(db, name, 2)
        out = folder / name
        evidence = export(folder, target, plan, out)
        require(report == evidence[0], "resume and export disagree")
        rows = json.loads(evidence[1])
        compare({}, plan, expected, json.loads(report), rows)
        require(rows[:SIZE] == json.loads(paused[1]), "resume rewrote the committed prefix")
        for data in (*paused, *evidence, (folder / "plan.json").read_bytes()):
            check_public(data)
        run(old / "interrupt.test", "-test.run=^TestReadRehearsalExport$", cwd=out,
            env=dict(target, ALNICO_TEST_READER="1"))
    checks.update(resume="pass", previous_reader="pass", redaction="pass")


if __name__ == "__main__":
    head = run("git", "rev-parse", "HEAD").decode().strip()
    report = dict(commit=head, previous=PREVIOUS, checks={})
    path = ROOT / "dist/evidence/compatibility.json"
    path.parent.mkdir(parents=True, exist_ok=True)
    try:
        with tempfile.TemporaryDirectory() as tmp, cluster() as db:
            rehearse(Path(tmp), db, report["checks"])
    finally:
        path.write_bytes(encode(report) + b"\n")
    validate_compatibility(report, head)
    print("PASS", path.read_text().strip())

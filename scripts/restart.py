"""Run fault cases only in a dedicated, disposable PostgreSQL cluster."""

import hashlib
import json
import os
import subprocess
import sys
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SEED = 17
QUERY = json.loads((ROOT / "testdata/payout-17/request.json").read_bytes())
AS_OF = "2026-03-03T09:00:00Z"
PAGES = 100
SIZE = 100
COVERAGE = [
    dict(start=QUERY["start"], end_exclusive=AS_OF, status="covered"),
    dict(start=AS_OF, end_exclusive=QUERY["end_exclusive"], status="unknown"),
]


def require(condition, message):
    if not condition:
        raise ValueError(message)


def encode(value):
    return json.dumps(value, separators=(",", ":")).encode()


def sha(data):
    return hashlib.sha256(data).hexdigest()


def generate(folder, count=PAGES * SIZE):
    # Independent wire-format oracle. Hash the input fields in the pinned
    # synthetic-refunds/1 order, without using Alnico's revision function.
    records = []
    expected = {}
    for i in range(count):
        row = dict(scope=QUERY["scope"], kind="refund", record_id=f"rf_{i:05}",
                   amount_minor=(i * 7919 + SEED) % 100003, currency="USD",
                   sale_id=f"ch_{i // 2:05}", occurred_at="2026-03-02T13:30:00Z")
        records.append(row)
        expected[row["record_id"]] = dict(row, revision=sha(encode(row)), schema_version="observation/1",
                                          channel="provider_api", provider_event_id=None,
                                          observed_at=AS_OF, action="import")
    (folder / "visible.json").write_bytes(encode(dict(as_of=AS_OF, records=records, next_cursor=None)))
    (folder / "request.json").write_bytes(encode(QUERY))
    return expected


def check_public(data):
    for marker in (b"local_matrix", b"rk_test_rehearsal", b"page-", b"postgres://"):
        require(marker not in data, "credential or cursor leaked in operator output")


def run(*cmd, cwd=ROOT, data=None, env=None, code=0, diagnostic=None):
    result = subprocess.run(cmd, cwd=cwd, env=env, input=data, capture_output=True, timeout=180)
    if env is not None:
        check_public(result.stdout)
        check_public(result.stderr)
    if diagnostic is not None:
        require(diagnostic in result.stderr, "unexpected diagnostic")
    if result.returncode != code:
        raise RuntimeError(f"{Path(cmd[0]).name}: expected exit {code}, got {result.returncode}: "
                           + result.stderr.decode(errors="replace")[:500])
    return result.stdout


def head():
    return run("git", "rev-parse", "HEAD").decode().strip()


def candidate_head():
    commit = head()
    require(commit == os.getenv("GITHUB_SHA", commit), "checkout differs from workflow commit")
    require(not run("git", "status", "--porcelain"), "candidate requires a clean checkout")
    return commit


@contextmanager
def evidence_file(name):
    target = ROOT / "dist/evidence" / f"{name}.json"
    target.parent.mkdir(parents=True, exist_ok=True)
    target.unlink(missing_ok=True)
    partial = target.with_suffix(".partial.json")
    partial.unlink(missing_ok=True)
    commit = head() if name == "subset" else candidate_head()
    yield partial, commit
    if name != "subset":
        require(candidate_head() == commit, "checkout changed during rehearsal")
    partial.replace(target)


class Cluster:
    def __init__(self, container):
        self.container = container
        self.port = run("docker", "port", container, "5432/tcp").decode().strip().split(":")[-1]

    def sql(self, db, sql):
        return run("docker", "exec", "-i", self.container, "psql", "-XqAt", "-U", "postgres",
                   "-d", db, "-v", "ON_ERROR_STOP=1", "-v", "app_password=local_matrix",
                   data=sql.encode()).decode().strip()

    def env(self, db):
        return dict(os.environ, ALNICO_STRIPE_TEST_KEY="rk_test_rehearsal", ALNICO_SCOPE=encode(QUERY["scope"]).decode(),
                    ALNICO_DATABASE_URL=f"postgres://alnico_app:local_matrix@127.0.0.1:{self.port}/{db}?sslmode=disable")


@contextmanager
def cluster():
    cid = run("docker", "run", "--rm", "-d", "-p", "127.0.0.1::5432",
              "-e", "POSTGRES_PASSWORD=local_bootstrap", "-e", "POSTGRES_DB=fresh",
              "postgres:16").decode().strip()
    try:
        db = Cluster(cid)
        for _ in range(60):
            if subprocess.call(["docker", "exec", cid, "pg_isready", "-q", "-h", "127.0.0.1",
                                "-U", "postgres", "-d", "fresh"]) == 0:
                break
            time.sleep(1)
        else:
            raise RuntimeError("PostgreSQL startup timeout")
        yield db
    finally:
        run("docker", "rm", "-f", cid)


def build(folder, source=ROOT):
    run("go", "build", "-o", folder / "alnico", "./cmd/alnico", cwd=source)
    run("go", "test", "-c", "-o", folder / "interrupt.test", "./internal/syncer", cwd=source)


def preview(folder, env):
    raw = run("./alnico", "sync", "--provider-dir", ".", "--preview", "--request", "request.json",
              "--plan-out", "plan.json", env=env, cwd=folder, code=3)
    require(raw == (folder / "plan.json").read_bytes(), "review differs from plan")
    return json.loads(raw)


def interrupt(folder, env, point, page):
    run("./interrupt.test", "-test.run=^TestInterruptPage$", cwd=folder, code=71,
        env=dict(env, ALNICO_TEST_FAULT=point, ALNICO_TEST_PAGE=str(page)))


def check_progress(db, name, pages, runs=1):
    # Use the disposable cluster owner so unexpected rows outside the scope
    # cannot disappear behind row-level security.
    actual = db.sql(name, f"""
        SELECT (SELECT count(*) FROM alnico.runs),
               (SELECT count(*) FROM alnico.pages),
               (SELECT count(*) FROM alnico.checkpoints),
               (SELECT coalesce(sum(revision),0) FROM alnico.checkpoints
                 WHERE query_key='synthetic-refunds/1/{sha(encode(QUERY))}'
                 AND scope='{encode(QUERY["scope"]).decode()}'::jsonb),
               (SELECT count(*) FROM alnico.observations);
    """)
    require(actual == f"{runs}|{pages}|{int(pages > 0)}|{pages}|{pages*SIZE}", f"expected {pages} durable pages, got {actual}")


def expected_report(plan, count):
    return dict(schema_version="report/1", deliveries=0, run_id=plan["plan_id"], query=QUERY,
                plan_digest=plan["digest"], as_of=AS_OF, checkpoint=count // SIZE,
                committed_pages=count // SIZE, traversal_complete=True, imports=count, repeats=0,
                inventory_counts={"initial": count}, conflicts=[], coverage=COVERAGE,
                unconfirmed=[], next_step="review conflicts and rescan uncovered intervals")


def check_fields(name, actual, expected):
    # Python treats True, 1 and 1.0 as equal. JSON distinguishes them.
    fields = [k for k in actual.keys() | expected.keys() if k not in actual or k not in expected
              or json.dumps(actual[k], sort_keys=True) != json.dumps(expected[k], sort_keys=True)]
    require(not fields, f"changed {name} fields: {fields}")


def compare(result, plan, expected, report, rows):
    result["uncovered"] = [i for i in report["coverage"] if i["status"] != "covered"]
    records = {row["record_id"] for row in rows}
    ids = {row["observation_id"] for row in rows}
    result["duplicates"] = len(rows) - min(len(records), len(ids))
    require(not result["duplicates"] and all(isinstance(i, str) and i.strip() for i in ids),
            "duplicate or invalid identity")
    require(records == expected.keys(), "missing or extra refund")
    check_fields("report", report, expected_report(plan, len(expected)))
    for row in rows:
        key = row["record_id"]
        require(type(row["amount_minor"]) is int and row == dict(expected[key], observation_id=row["observation_id"]),
                f"changed evidence for {key}")


def export(folder, env, plan, out):
    report = run("./alnico", "export", "--run", plan["plan_id"], "--out", out,
                 cwd=folder, env=env, code=3)
    require(report == (out / "report.json").read_bytes(), "export changed report")
    observations = (out / "observations.json").read_bytes()
    manifest = (out / "manifest.json").read_bytes()
    check_public(observations)
    check_public(manifest)
    expected = dict(schema_version="evidence/1", connector="synthetic-refunds/1", query=QUERY,
                    run_id=plan["plan_id"], partial=True, coverage=json.loads(report)["coverage"],
                    sha256={"report.json": sha(report), "observations.json": sha(observations)})
    check_fields("manifest", json.loads(manifest), expected)
    return report, observations, manifest


def scan(db, folder, plan, expected, fault, result):
    point, page = fault
    name = f"{point}_{page:03}"
    db.sql("postgres", f"CREATE DATABASE {name} TEMPLATE fresh")
    try:
        env = db.env(name)
        if point == "clean":
            args = ["--apply", "plan.json", "--expect-digest", plan["digest"]]
        else:
            interrupt(folder, env, point, page)
            check_progress(db, name, page - (point == "before"))
            args = ["--resume", plan["plan_id"], "--plan", "plan.json"]
        report = run("./alnico", "sync", "--provider-dir", ".", *args, cwd=folder, env=env, code=3)
        with tempfile.TemporaryDirectory(dir=folder) as tmp:
            evidence = export(folder, env, plan, Path(tmp) / "first")
            require(report == evidence[0], "apply and export disagree")
            compare(result, plan, expected, json.loads(report), json.loads(evidence[1]))
            retry = run("./alnico", "sync", "--provider-dir", ".", "--resume", plan["plan_id"],
                        "--plan", "plan.json", cwd=folder, env=env, code=3)
            require(retry == report and export(folder, env, plan, Path(tmp) / "again") == evidence,
                    "stored evidence changed on retry")
        check_progress(db, name, PAGES)
    finally:
        db.sql("postgres", f"DROP DATABASE {name} WITH (FORCE)")


def cases(full):
    return [(point, page) for page in (range(1, PAGES+1) if full else [1, 50, 100])
            for point in ("before", "after")]


def validate_matrix(report, commit, full):
    inputs = [report["seed"], report["records"], report["pages"]]
    require(report["commit"] == commit and encode(inputs) == encode([SEED, PAGES * SIZE, PAGES]),
            "wrong matrix input")
    expected = [("clean", 0)] + cases(full)
    actual = [(r["point"], r["page"]) for r in report["results"]]
    require(all(type(page) is int for _, page in actual) and sorted(actual) == sorted(expected),
            "missing or repeated case")
    for r in report["results"]:
        require(r["case"] == f'{r["point"]}_{r["page"]:03}' and r["verdict"] == "pass"
                and type(r["duplicates"]) is int and r["duplicates"] == 0 and r["uncovered"] == COVERAGE[1:]
                and type(r["seconds"]) in (int, float) and 0 < r["seconds"] < float("inf"),
                f'invalid result for {r["case"]}')


def main(full, partial, commit):
    report = dict(commit=commit, seed=SEED, pages=PAGES, records=PAGES * SIZE, results=[])
    with tempfile.TemporaryDirectory() as tmp, cluster() as db:
        folder = Path(tmp)
        build(folder)
        expected = generate(folder)
        for migration in sorted((ROOT / "db").glob("*.sql")):
            db.sql("fresh", migration.read_text())
        plan = preview(folder, db.env("fresh"))
        require(len(plan["pages"]) == PAGES and all(len(p["actions"]) == SIZE for p in plan["pages"]),
                "unexpected page boundaries")

        def exercise(fault):
            point, page = fault
            start = time.monotonic()
            result = dict(case=f"{point}_{page:03}", point=point, page=page, verdict="fail",
                          duplicates=None, uncovered=None)
            try:
                scan(db, folder, plan, expected, fault, result)
                result["verdict"] = "pass"
            except Exception as error:
                print(result["case"], error, file=sys.stderr)
            result["seconds"] = round(time.monotonic() - start, 4)
            return result

        def record(result):
            print(result["case"], result["verdict"], result["seconds"], flush=True)
            report["results"].append(result)
            partial.write_bytes(encode(report) + b"\n")

        record(exercise(("clean", 0)))
        require(report["results"][0]["verdict"] == "pass", "clean scan failed")
        with ThreadPoolExecutor(max_workers=4) as pool:
            for result in pool.map(exercise, cases(full)):
                record(result)
    validate_matrix(report, commit, full)


if __name__ == "__main__":
    require(sys.argv[1:] in (["full"], ["subset"]), "expected full or subset")
    full = sys.argv[1] == "full"
    with evidence_file("restart" if full else "subset") as (partial, commit):
        main(full, partial, commit)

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
        expected[row["record_id"]] = dict(row, revision=sha(encode(row)))
    (folder / "visible.json").write_bytes(encode(dict(as_of=AS_OF, records=records, next_cursor=None)))
    (folder / "request.json").write_bytes(encode(QUERY))
    return expected


def run(*cmd, cwd=ROOT, data=None, env=None, code=0):
    result = subprocess.run(cmd, cwd=cwd, env=env, input=data, capture_output=True, timeout=180)
    if result.returncode != code:
        raise RuntimeError(f"{Path(cmd[0]).name}: expected exit {code}, got {result.returncode}: "
                           + result.stderr.decode(errors="replace")[:500])
    return result.stdout


class Cluster:
    def __init__(self, container):
        self.container = container
        self.port = run("docker", "port", container, "5432/tcp").decode().strip().split(":")[-1]

    def sql(self, db, sql):
        return run("docker", "exec", "-i", self.container, "psql", "-XqAt", "-U", "postgres",
                   "-d", db, "-v", "ON_ERROR_STOP=1", "-v", "app_password=local_matrix",
                   data=sql.encode()).decode().strip()

    def env(self, db):
        return dict(os.environ, ALNICO_SCOPE=encode(QUERY["scope"]).decode(),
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


def check_progress(db, name, pages):
    # Use the disposable cluster owner so unexpected rows outside the scope
    # cannot disappear behind row-level security.
    actual = db.sql(name, """
        SELECT (SELECT count(*) FROM alnico.runs),
               (SELECT count(*) FROM alnico.pages),
               (SELECT coalesce(sum(revision),0) FROM alnico.checkpoints),
               (SELECT count(*) FROM alnico.observations);
    """)
    require(actual == f"1|{pages}|{pages}|{pages*SIZE}", f"expected {pages} durable pages, got {actual}")


def scan(db, folder, plan, expected, fault):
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
        check_progress(db, name, PAGES)
        with tempfile.TemporaryDirectory(dir=folder) as tmp:
            out = Path(tmp) / "out"
            exported = run("./alnico", "export", "--run", plan["plan_id"], "--out", out,
                           cwd=folder, env=env, code=3)
            require(exported == report, "export changed report")
            rows = json.loads((out / "observations.json").read_bytes())
            require(len(rows) == len(expected) and
                    {(r["record_id"], r["revision"]) for r in rows} ==
                    {(key, r["revision"]) for key, r in expected.items()}, "unexpected revision set")
        print(name, "PASS", flush=True)
    finally:
        db.sql("postgres", f"DROP DATABASE {name} WITH (FORCE)")


def cases(full):
    return [(point, page) for page in (range(1, PAGES+1) if full else [1, 50, 100])
            for point in ("before", "after")]


def main(full):
    with tempfile.TemporaryDirectory() as tmp, cluster() as db:
        folder = Path(tmp)
        build(folder)
        expected = generate(folder)
        for migration in sorted((ROOT / "db").glob("*.sql")):
            db.sql("fresh", migration.read_text())
        plan = preview(folder, db.env("fresh"))
        require(len(plan["pages"]) == PAGES and all(len(p["actions"]) == SIZE for p in plan["pages"]),
                "unexpected page boundaries")
        scan(db, folder, plan, expected, ("clean", 0))
        with ThreadPoolExecutor(max_workers=4) as pool:
            list(pool.map(lambda fault: scan(db, folder, plan, expected, fault), cases(full)))


if __name__ == "__main__":
    require(sys.argv[1:] in (["full"], ["subset"]), "expected full or subset")
    main(sys.argv[1] == "full")

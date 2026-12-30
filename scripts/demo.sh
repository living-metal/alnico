#!/usr/bin/env bash
# Disposable PostgreSQL and a synthetic provider only. Never use operator credentials.
set -euo pipefail
fixture=testdata/payout-17
out=$(mktemp -d)
alnico=bin/alnico
if [[ $# -gt 1 ]]; then echo "Expected at most one archive" >&2; exit 1; fi
if [[ $# == 1 ]]; then
  mkdir "$out/install"
  tar -xzf "$1" -C "$out/install"
  cd "$out/install"
  alnico=./alnico
fi
db=$(docker run --rm -d -e POSTGRES_PASSWORD=local_demo -e POSTGRES_DB=alnico -p 127.0.0.1::5432 postgres:16)
trap 'docker rm -f "$db" >/dev/null' EXIT
port=$(docker port "$db" 5432/tcp | cut -d: -f2)
for _ in {1..60}; do
  if docker exec "$db" pg_isready -h 127.0.0.1 -U postgres -d alnico >/dev/null; then break; fi
  sleep 1
done
psql_cmd=(docker exec -i "$db" psql -q -U postgres -d alnico -v ON_ERROR_STOP=1)
"${psql_cmd[@]}" -v app_password=alnico_demo < db/001_recovery.sql
"${psql_cmd[@]}" < db/002_cursor_expiry.sql
export ALNICO_DATABASE_URL="postgres://alnico_app:alnico_demo@127.0.0.1:$port/alnico?sslmode=disable"
export ALNICO_TEST_DATABASE_URL="$ALNICO_DATABASE_URL"
export ALNICO_SCOPE
ALNICO_SCOPE=$(jq -c .scope "$fixture/request.json")

# An administrative connection would bypass the scope policies.
status=0
ALNICO_DATABASE_URL="postgres://postgres:local_demo@127.0.0.1:$port/alnico?sslmode=disable" \
  "$alnico" sync --provider-dir "$fixture/provider" --preview --request "$fixture/request.json" --plan-out "$out/unsafe.json" \
  2>"$out/privileged.log" || status=$?
[[ $status == 2 && ! -e "$out/unsafe.json" ]]
grep -q 'row security inactive' "$out/privileged.log"

# Exercise real process exits without adding crash switches to the shipped CLI.
if [[ $# == 0 ]]; then
  go test -count=1 -v -run '^TestCrash$' ./internal/syncer
fi

# The frozen request is in canonical field order. Seed the demo checkpoint.
key=$(jq -cj . "$fixture/request.json" | shasum -a 256 | cut -d' ' -f1)
"${psql_cmd[@]}" -v scope="$ALNICO_SCOPE" -v key="synthetic-refunds/1/$key" <<'SQL'
INSERT INTO alnico.checkpoints(scope,query_key,revision) VALUES (:'scope',:'key',14);
SQL

# Check that both uncovered intervals and conflicts return partial results.
partial() {
  local code=0
  "$alnico" "$@" 2>> "$out/diagnostics.log" || code=$?
  if [[ $code != 3 ]]; then cat "$out/diagnostics.log" >&2; echo "Expected partial result, got $code" >&2; exit 1; fi
}
sync_args=(sync --inventory "$fixture/inventory.json" --provider-dir "$fixture/provider")
scan() {
  local name=$1
  shift
  local plan="$out/$name.json"
  partial "${sync_args[@]}" --preview --request "$fixture/request.json" --plan-out "$plan" "$@" > "$out/$name.review"
  partial "${sync_args[@]}" --apply "$plan" --expect-digest "$(jq -r .digest "$out/$name.review")" "$@" > "$out/$name.report"
}
scan first
run=$(jq -r .run_id "$out/first.report")
partial "${sync_args[@]}" --resume "$run" --plan "$out/first.json" > "$out/resume.report"
cmp "$out/first.report" "$out/resume.report"
partial export --beryl --run "$run" --out "$out/evidence" > "$out/export.report"
jq -e --slurpfile observations "$out/evidence/observations.json" '
  .[0] as $b | $observations[0][0] as $o |
  $b.schema_version == "beryl.observation/0.1" and $b.observation_id == $o.observation_id and
  $b.source.record_id == $o.record_id and ($b.source | has("provider_event_id")) and
  $b.source.provider_event_id == null and $b.source.channel == "provider_api" and
  $b.amount_minor == 500 and $b.currency == "USD" and $b.direction == "debit" and
  $b.references == [{"namespace":"provider.sale","id":"ch_017"}]
' "$out/evidence/beryl.json" >/dev/null
scan overlap
scan denied --deny-until 2026-03-02T00:00:00Z

jq -e --slurpfile expected "$fixture/expected.json" --slurpfile preview "$out/first.json" \
  --slurpfile overlap "$out/overlap.report" --slurpfile denied "$out/denied.report" \
  --slurpfile observations "$out/evidence/observations.json" '
  $expected[0] as $e | $observations[0][0] as $o |
  $preview[0].checkpoint == $e.checkpoint.preview and .checkpoint == $e.checkpoint.commit and
  .imports == $e.counts.imports and .deliveries == 0 and .inventory_counts.absent == 1 and
  .coverage[-1].status == "unknown" and .coverage[-1].start == $e.unknown_from and
  $overlap[0].imports == 0 and $overlap[0].repeats == 1 and
  $denied[0].coverage[0].status == "unavailable" and
  ($observations[0]|length) == 1 and $o.scope == $e.scope and $o.record_id == $e.record_id and
  $o.channel == $e.channel and ($o | has("provider_event_id")) and $o.provider_event_id == null and
  $o.amount_minor == $e.amount_minor and $o.currency == $e.currency and
  $o.occurred_at == $e.occurred_at and $o.observed_at == $e.observed_at
  ' "$out/evidence/report.json" >/dev/null
jq '.[0] | {obs_018: .observation_id}' "$out/evidence/observations.json" > "$out/fixture-aliases.json"
# Before first visibility, even an elapsed window is unproven.
jq '.end_exclusive="2026-03-03T00:00:00Z"' "$fixture/request.json" > "$out/early.json"
partial "${sync_args[@]}" --preview --request "$out/early.json" --as-of 2026-03-03T08:59:59Z \
  --plan-out "$out/pending.json" > "$out/pending.review"
jq -e '.coverage[0].status == "unknown" and .inventory_coverage.status == "incomplete"' "$out/pending.review" >/dev/null

# Isolate conflict handling from gaps by using a fully visible window.
mkdir "$out/changed"
jq '.records[0].status="changed"' "$fixture/provider/visible.json" > "$out/changed/visible.json"
sync_args=(sync --inventory "$fixture/inventory.json" --provider-dir "$out/changed")
scan conflict --as-of 2026-03-04T00:00:00Z
scan repeated-conflict --as-of 2026-03-04T00:00:00Z
jq -e '.coverage[0].status == "covered" and .conflicts == ["rf_018"] and .repeats == 1' \
  "$out/repeated-conflict.report" >/dev/null

echo "PASS  Payout 17 · checkpoint 14 → 15 · 1 import · 0 repeat imports · 0 deliveries"
echo "Reports and evidence in $out"

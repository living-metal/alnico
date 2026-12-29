![Alnico — Provider sync and backfill](https://assets.livingmetal.dev/brand/alnico/github/readme-banner.png)

# Alnico

**Find the missing records.** Preview provider history against a local inventory, import reviewed pages into PostgreSQL and resume after interruption.

This development build supports synthetic USD refunds only. The [product brief](BRIEF.md) and [implementation plan](docs/implementation.md) describe the path to v1.0.0.

## Recover Payout 17

Install [mise](https://mise.jdx.dev/), Docker, jq and a C compiler. Review `mise.toml` and run the following from the repository root.

```sh
mise trust
make tools
mise exec -- make demo
```

The demo creates a temporary PostgreSQL 16 container bound to loopback. It tests process exits immediately before and after commit, then runs the CLI against the [synthetic fixtures](testdata/payout-17/README.md). It removes the container and prints the directory holding your results.

Look for checkpoint 14 advancing to 15, one USD 5.00 API refund and zero new imports on overlap. The refund first appears at 09:00 UTC on 3 March 2026. The last 15 hours of the request remain unknown. The denied-day variant also marks 1 March unavailable. No webhook or ledger posting is created.

## Run individual commands

Use a disposable PostgreSQL cluster. Apply [001_recovery.sql](db/001_recovery.sql) once as an administrator with `psql -v ON_ERROR_STOP=1 -v app_password=local_demo -f db/001_recovery.sql`. This creates cluster roles. Then apply [002_cursor_expiry.sql](db/002_cursor_expiry.sql) with `psql -v ON_ERROR_STOP=1 -f db/002_cursor_expiry.sql`. For an existing v0.1.0 database, apply only the second migration before running this build. Use a local demo password only on an isolated test instance.

Set `ALNICO_DATABASE_URL` to the application connection string for `alnico_app`. The operator supplies a trusted scope separately from the request. Row policies enforce that scope for each transaction. The application role can set the scope, so keep database credentials with the trusted operator. Never give them to tenants.

```sh
export ALNICO_SCOPE='{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"demo"}'
fixtures=testdata/payout-17
bin/alnico sync --preview --request "$fixtures/request.json" \
  --inventory "$fixtures/inventory.json" --plan-out plan.json
```

Review the JSON on stdout. Save its `digest` and `plan_id` independently as `DIGEST` and `RUN_ID`. A fresh database starts at checkpoint zero. Only the demo seeds checkpoint 14.

```sh
bin/alnico sync --apply plan.json --expect-digest "$DIGEST" --inventory "$fixtures/inventory.json"
# After interruption, use the same plan and inventory.
bin/alnico sync --resume "$RUN_ID" --plan plan.json --inventory "$fixtures/inventory.json"
bin/alnico export --run "$RUN_ID" --out evidence
```

- Omit inventory on every invocation for an initial import. A supplied empty inventory makes a different claim.
- Use `--provider-dir` to select a synthetic directory containing `visible.json`. The local reader uses the snapshot's visibility time by default. Set `--as-of` and `--deny-until` to RFC 3339 instants to vary the synthetic clock and access. Repeat those flags on apply and resume.
- Exit 0 means complete. Exit 3 preserves a partial result or conflict for review. Exit 2 indicates invalid input or an operation that could not proceed. Diagnostics go to stderr. Use the run ID to check committed progress after a lost response.
- If a reviewed page changes, stop and preview again. Earlier pages remain committed. Use fresh paths for plans and exports. A complete export directory has a manifest with SHA-256 digests for the report and observations. Check its `partial` flag before using it.
- These formats are provisional. Limit each plan to 4 MiB and 1,000 pages. Use a narrower window if a limit is exceeded.

## Recover from a failed page

The synthetic HTTP reader allows three attempts per page, five seconds per attempt and 12 seconds overall. It honors `Retry-After` within that budget and limits responses to 1 MiB. The CLI reads the local snapshot directly.

- If the connection drops around commit, `commit_unknown` means the report shows the last confirmed checkpoint. Reconnect and resume with the original plan. Alnico checks the stored page results and continues from the first uncommitted page. A finished run returns the same report.
- If a competing writer changes the checkpoint or a reviewed action, preview again. Check the committed pages before approving a replacement.
- If the provider rejects a continuation, the old run stays partial. Use a new request that covers the entire previous window. Widen the bounds to include any additional lookback you need. Keep the same scope and review the new plan before applying it.

```sh
bin/alnico sync --preview --rescan-of "$RUN_ID" --request wider-request.json \
  --inventory "$fixtures/inventory.json" --plan-out rescan.json
```

A rescan counts stored revisions as repeats. It leaves the old report intact. An interval stays unknown until the source provides coverage.

## Inspect revisions and origins

The synthetic reader accepts an optional refund `status` and a positive, increasing integer `provider_revision`. Omit the revision or use zero when order is unknown. A new, older revision is preserved as stale evidence. Different content under one revision number or a change without a known order creates a conflict. The export retains the conflicting observations even if a later scan sees only the original value.

A late refund webhook in the supplied inventory appears under `webhooks` in the report. Its event ID stays with the webhook. The API observation keeps a null event ID.

See [Contributing](CONTRIBUTING.md), [CI and releases](docs/ci-cd.md) and the [security policy](SECURITY.md).

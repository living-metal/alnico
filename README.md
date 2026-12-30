![Alnico — Provider sync and backfill](https://assets.livingmetal.dev/brand/alnico/github/readme-banner.png)

# Alnico

**Find the missing records.** Preview provider history against a local inventory, import reviewed pages into PostgreSQL and resume after interruption.

Alnico reads synthetic USD refunds. An experimental reader covers Stripe test mode and has only met simulated responses. Scripts can rely on the [v1 reference](docs/reference.md) for commands, exit codes and formats. The [support matrix](docs/support.md) lists what was tested.

## Recover Payout 17

From a downloaded archive, extract the files together and follow [Run individual commands](#run-individual-commands) from the extracted directory. The archive includes the binary, both migrations and the Payout 17 fixtures.

From a source checkout, install [mise](https://mise.jdx.dev/), Docker, jq and a C compiler. Review `mise.toml` and run the following from the repository root.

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
alnico=./alnico  # Use bin/alnico in a source checkout.
"$alnico" sync --provider-dir "$fixtures/provider" --preview --request "$fixtures/request.json" \
  --inventory "$fixtures/inventory.json" --plan-out plan.json
```

Review the JSON on stdout. Save its `digest` and `plan_id` independently as `DIGEST` and `RUN_ID`. A fresh database starts at checkpoint zero. Only the demo seeds checkpoint 14.

```sh
"$alnico" sync --provider-dir "$fixtures/provider" --apply plan.json --expect-digest "$DIGEST" --inventory "$fixtures/inventory.json"
# After interruption, use the same plan and inventory.
"$alnico" sync --provider-dir "$fixtures/provider" --resume "$RUN_ID" --plan plan.json --inventory "$fixtures/inventory.json"
"$alnico" export --run "$RUN_ID" --out evidence
```

- Omit inventory on every invocation for an initial import. A supplied empty inventory makes a different claim.
- Synthetic sync commands require `--provider-dir`. Select the same synthetic directory containing `visible.json` for preview, apply and resume. The local reader uses the snapshot's visibility time by default. Set `--as-of` and `--deny-until` to RFC 3339 instants to vary the synthetic clock and access. Repeat those flags on apply and resume.
- Check `inventory_coverage` in the plan and report before interpreting an absence. Inventory counts refer to distinct refund IDs in the supplied file comparison. An incomplete or out-of-window inventory cannot establish a lost webhook. Provider `coverage` is separate. Before the snapshot becomes visible, readable intervals remain unknown.
- Exit 0 means provider traversal and coverage are complete with no unresolved conflicts. Exit 2 needs a fix. Exit 3 preserves a partial result or conflict for review. Exit 4 needs a new preview. Exit 5 is temporary or uncertain, so repeat the same command. Diagnostics go to stderr. See [exit codes](docs/reference.md#exit-codes).
- If a reviewed page changes, stop and preview again. Earlier pages remain committed. Use fresh paths for plans and exports. A complete export directory has a manifest with SHA-256 digests for the report and observations. Check its `partial` flag before using it.
- Requests and plans are limited to 4 MiB each. A plan can cover up to 1,000 pages. Inventory files can be up to 64 MiB. Use a narrower window if a page or plan limit is exceeded.
- A plan also lists every inventory refund that the provider did not return. If the error counts these refunds, limit the inventory file to the request window. A narrower window alone makes that list longer.

## Recover from a failed page

The [recovery guide](docs/upgrade.md#when-a-scan-stops) lists each result and what to do about it.

The Stripe reader allows three attempts per request, five seconds per attempt and 12 seconds overall. It honors `Retry-After` within that budget and limits responses to 1 MiB. The synthetic CLI reads the local snapshot directly.

- When `commit_unknown` is true, follow `next_step`. If the connection drops while creating the run, reconnect and repeat `--apply` with the same plan and approval digest. This works whether the run exists or creation rolled back. If a page commit is uncertain, reconnect and resume with the original plan. Alnico checks the stored page results and continues from the first uncommitted page. A finished run returns the same report.
- New previews use UTC window bounds. Equivalent offsets share a checkpoint. Resume older plans with the original file to keep their existing checkpoint. New plans use `plan/3` to record when a repeated refund revision is stale. They retain the compact `webhook_receipts` introduced in `plan/2`. Approved `plan/1` and `plan/2` files still apply, resume and export.
- Preview and export may wait for a safe database snapshot while other operators write. Alnico retries a write transaction up to 40 times, with short random waits, when PostgreSQL confirms a serialization failure or deadlock. Unrelated tenants can cause these. If the command still reports `database busy`, repeat it with the same plan. It never retries an uncertain commit. If a competing writer changes the checkpoint or a reviewed action, preview again. Check the committed pages before approving a replacement.
- If the selected snapshot is too short for the saved page, check the directory and clock. Resume with the original source. This leaves the run open.
- If the provider confirms an expired continuation, the old run stays partial. Use a new request that covers the entire previous window. Widen the bounds to include any additional lookback you need. Keep the same scope and review the new plan before applying it. Alnico rejects an invalid rescan before it reads the provider.

```sh
"$alnico" sync --provider-dir "$fixtures/provider" --preview --rescan-of "$RUN_ID" --request wider-request.json \
  --inventory "$fixtures/inventory.json" --plan-out rescan.json
```

A rescan counts stored revisions as repeats. It leaves the old report intact. An interval stays unknown until the source provides coverage.

## Inspect revisions and origins

The synthetic reader accepts an optional refund `status` and a positive, increasing integer `provider_revision`. Omit the revision or use zero when order is unknown. A new, older revision is preserved as stale evidence. Different content under one revision number or a change without a known order creates a conflict. The export retains the conflicting observations even if a later scan sees only the original value.

Alnico compares occurrence times in UTC and retains the original offset in the observation. Existing observations keep their stored IDs. If an older approval uses a different fingerprint, preview again before continuing.

A late refund webhook in the supplied inventory appears under `webhooks` in the report. Its event ID stays with the webhook. The API observation keeps a null event ID.

See the [v1 reference](docs/reference.md), [upgrade and recovery](docs/upgrade.md), [Contributing](CONTRIBUTING.md), [CI and releases](docs/ci-cd.md) and the [security policy](SECURITY.md).


## Stripe test mode (experimental)

The [connector manifest](testdata/stripe/manifest.json) pins API version `2025-03-31.basil`. The reader uses the [account associated with the key](https://github.com/stripe/stripe-go/blob/master/account/client.go) and [lists refunds](https://docs.stripe.com/api/refunds/list). It supports direct test accounts and charge-backed USD refunds. It rejects live keys, redirects, other accounts and unsupported rows. It does not use a Connect override.

For an optional account check, use a disposable database and supply `ALNICO_STRIPE_TEST_KEY` through your secret manager. Prefer a restricted test key with read access to the account and refunds. Set `ALNICO_SCOPE` to your own tenant, environment `test`, provider `stripe` and the key owner's account ID. Copy [the example request](testdata/stripe/request.json) into a private file. Update its scope to match and select a past window. Do not put credentials in requests, plans or logs.

```sh
alnico sync --stripe-test --preview --request request.json --plan-out plan.json
# After reviewing the plan and recording its digest separately
alnico sync --stripe-test --apply plan.json --expect-digest "$DIGEST"
alnico sync --stripe-test --resume "$RUN_ID" --plan plan.json
```

The creation filter includes the start and excludes the end, at whole-second precision. The reader follows [starting_after](https://docs.stripe.com/api/pagination) in provider order even when timestamps tie. It maps creation time to `occurred_at` and records the API read separately as `observed_at`. To find a later change to an older refund, move the start back to include its creation. A new read can show the current status. Intermediate transitions may be missing and unordered changes remain conflicts.

A completed Stripe traversal still returns exit 3 and unknown coverage. The list supplies no completeness guarantee. Keep account-backed results separate from offline test results. Export and resume of a finished run work without a Stripe key. A run with unread pages still verifies the account before reading refunds. Row errors use zero-based indexes and omit raw provider data.

## Supply an automatic payout report (experimental)

For Stripe exports, use `alnico export --run "$RUN_ID" --out evidence --payout-report payout.csv`. Supply the [itemized report](https://docs.stripe.com/reports/payout-reconciliation) type `payout_reconciliation.itemized.7` with the exact [selected columns](testdata/stripe/payout.csv) and a [metadata file](testdata/stripe/payout.csv.json) named by appending `.json` to the CSV path. The operator supplies the report run ID, account scope, payout type and SHA-256 of the raw CSV. A checksum binds the two files. The operator must verify their origin.

Only a unique source row in the refund category with an explicit automatic payout ID can establish membership. Multiple rows for one source, even across categories, leave membership unknown and set `ambiguous_source`. Check the original report for possible reversals. The balance transaction must be unique and agree with the observation. This profile checks lowercase `usd` and negative gross dollars with two decimal places. It leaves other formats, ambiguous rows and manual payouts unassigned. Omit the report when unavailable. Missing membership is unknown. Mismatched scopes or checksums stop the export. The optional `payouts.json` records the report and row behind each assignment separately from the API observation. Membership does not establish bank settlement.

## Exchange refund observations (experimental)

Use `alnico export --beryl --run "$RUN_ID" --out evidence` to include a checksummed `beryl.json` array alongside the original evidence. The [support matrix](docs/support.md) pins the candidate and identifies which handoffs use fixtures. The candidate carries the API observation ID, a null event ID, the scoped refund, explicit source references and non-negative USD cents. Only current, succeeded and unconflicted refunds appear as debits. Older numbered revisions carry `revision_state: stale` in the evidence. For plans before `plan/3`, a repeated numbered revision without proof of its order carries `revision_state: unverified`. Both stay out of the debit export. The synthetic fixture also accepts an omitted status. All revisions remain in `observations.json`, with `conflict: true` on every revision of a disputed refund for this run. Review coverage in the manifest before use. Attaching an observation to a refund never creates another deduction.

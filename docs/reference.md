# Alnico v1 reference

Alnico is the product. `alnico` is the command. This page defines what scripts can rely on throughout v1. The [support matrix](support.md) lists what was tested. The [recovery guide](upgrade.md) covers what to do when a scan stops.

## What v1 promises

Later 1.x releases keep the following.

- The commands, options and exit codes on this page keep their meaning.
- Request and `inventory/1` files that work today keep working.
- Saved `plan/1`, `plan/2` and `plan/3` files still apply, resume and export. An older release may refuse a plan from a newer one.
- Fields in `report/1`, `evidence/1` and `observation/1` keep their names, types and meaning. A release may add optional fields, options or enumerated values. Ignore fields you do not recognize. Send values you do not recognize to a person.

A change that breaks any of these needs a new schema version or a new major release.

**Not covered.** Error text, `next_step` wording, JSON key order, generated IDs, database tables, Go packages and the contents of a plan beyond the fields listed below can change.

**Experimental.** `--stripe-test`, `--payout-report` and `--beryl` can change in any release, along with `payouts.json` and `beryl.json`. The Stripe reader and payout links have only met simulated responses. Beryl has not published a format yet.

**Reserved.** `--rescan-of` replaces a run whose provider cursor expired. Neither v1 reader reports an expired cursor, so the option refuses every run today.

## Commands

| Command | Effect |
| --- | --- |
| `alnico sync SOURCE --preview --request FILE --plan-out FILE` | Read the provider and write a plan. The database stays unchanged. |
| `alnico sync SOURCE --apply PLAN --expect-digest DIGEST` | Import the reviewed pages, one transaction per page. |
| `alnico sync SOURCE --resume RUN_ID --plan PLAN` | Continue from the first uncommitted page. A finished run returns the same report. |
| `alnico export --run RUN_ID --out DIR` | Write the evidence for the committed pages to a new directory. |
| `alnico version`, `alnico help` | Print the version and commit or the usage. `sync --help` and `export --help` list options. |

`SOURCE` is `--provider-dir DIR` for a synthetic snapshot or `--stripe-test`. Options that take a value reject an empty one.

| Option | Use |
| --- | --- |
| `--inventory FILE` | Compare against your records. Pass the same file on preview, apply and resume. Omit it every time for an initial import. |
| `--rescan-of RUN_ID` | Preview only. Reserved. See above. |
| `--as-of TIME`, `--deny-until TIME` | Synthetic source only. Set the clock or hide the start of the window. Repeat them on apply and resume. |
| `--payout-report CSV`, `--beryl` | Export only. Experimental. |

| Variable | Value |
| --- | --- |
| `ALNICO_DATABASE_URL` | PostgreSQL connection string for `alnico_app`. |
| `ALNICO_SCOPE` | Trusted scope as JSON with `tenant_id`, `environment`, `provider` and `account_id`. Every input must match it. |
| `ALNICO_STRIPE_TEST_KEY` | Stripe test key. Never accepted on the command line. |

## Exit codes

| Code | Meaning | What a script should do |
| --- | --- | --- |
| 0 | Finished. Every page was read, coverage is complete and no conflict is open. | Continue. Check `unconfirmed` yourself, because it does not change the code. |
| 1 | The help or version text could not be written. | Check the output destination. |
| 2 | Invalid input or a failure that will not clear by itself. | Stop. Fix the cause shown on stderr. |
| 3 | Finished or exported with unknown coverage, unread pages or a conflict. | Keep the output. Send it for review. |
| 4 | The approval does not match what Alnico sees now. The provider data, checkpoint, inventory, clock, run ID or digest differs. | Stop. Check that you passed the reviewed inventory, clock and run ID. If you did, preview again and review the new plan. |
| 5 | Temporary or uncertain. The database or provider was unavailable, a database timeout passed, another process is applying the same plan or a commit reply was lost. | Repeat the same command. Limit the attempts and wait between them. |

Repeating a command after exit 5 cannot import a refund twice. Alnico checks the stored pages before it continues. A preview that exits 5 leaves no plan file. A wrong host name looks like an outage and also exits 5.

If a signal or crash ends the process, ignore the exit code. It can be any value, including 2. Repeat the same command. An interrupted preview needs a new `--plan-out` path and an interrupted export needs a new directory.

## Output

A successful command writes one JSON document to stdout. Diagnostics go to stderr. An apply or resume that stops after its run was opened also prints a report of the committed pages, whatever the exit code. Other failures print no JSON.

Decide from the exit code and the fields below. Do not parse stderr or `next_step`.

### Plan

Preview prints the plan and saves the same JSON to `--plan-out`. Read these fields. Treat the rest as private and never edit the file.

| Field | Meaning |
| --- | --- |
| `plan_id` | Becomes the run ID on apply. |
| `digest` | Record it when you review the plan. Pass it to `--expect-digest`. |
| `version` | `plan/3` for new plans. |
| `query`, `coverage`, `inventory_coverage`, `unconfirmed` | As in the report. |
| `pages[].actions[]` | One entry per refund read, with `record_id`, `inventory`, `action` and an optional `relation`. |

- `inventory` is `initial` without an inventory file. Otherwise it is `present` or `absent`.
- `action` is `import`, `repeat` or `conflict`.
- `relation` is `newer`, `stale`, `unordered` or `reused_revision`.
- `conflicting_revisions` lists every revision of a disputed refund. A repeat read of one keeps the action `repeat` but still makes the plan partial.

### Report

Apply, resume and export print `report/1`.

| Field | Meaning |
| --- | --- |
| `schema_version` | `report/1`. |
| `run_id`, `plan_digest` | The run and the approval it used. |
| `query` | The request, with the window in UTC for new plans. |
| `as_of` | When the reviewed view of the source was taken. |
| `checkpoint` | A counter of committed pages for this query. It says nothing about coverage. |
| `committed_pages`, `traversal_complete` | Pages Alnico confirmed as stored and whether that is all of them. After exit 5 this and the counts below are a minimum. |
| `imports`, `repeats` | New revisions stored without a conflict and revisions already stored. |
| `inventory_counts` | Distinct refunds by `initial`, `present` or `absent`. |
| `conflicts` | Refund IDs with revisions that disagree. |
| `coverage` | Intervals with `start`, `end_exclusive` and a `status` of `covered`, `unavailable` or `unknown`. |
| `unconfirmed` | Refunds in the inventory that the provider did not return. Null until every page is committed. |
| `inventory_coverage` | The coverage your inventory file declared. Absent without a file. |
| `webhooks` | Refund webhooks from the inventory that match a refund read by this run. Absent when there are none. |
| `rescan_of` | The expired run this one replaces, if any. |
| `commit_unknown` | True when the database connection dropped before Alnico could confirm its progress. Exit code 5. |
| `deliveries` | Always 0. Alnico never sends deliveries. |
| `next_step` | Advice for a person. |

### Evidence

Export creates a private directory and writes `manifest.json` last. A directory without a manifest is unfinished. The manifest is `evidence/1`.

| Field | Meaning |
| --- | --- |
| `schema_version`, `connector` | `evidence/1` and the reader that produced the run. |
| `query`, `run_id`, `coverage` | As in the report. |
| `partial` | True under the same conditions as exit code 3. |
| `sha256` | Digest of each other file in the directory. |

`report.json` holds the report. `observations.json` holds an array of `observation/1`, one per stored revision this run refers to.

| Field | Meaning |
| --- | --- |
| `schema_version`, `observation_id` | `observation/1` and a generated ID. |
| `scope`, `kind`, `record_id` | Identify the refund. `kind` is `refund`. |
| `amount_minor`, `currency` | Whole cents, never negative, with the currency. |
| `sale_id`, `balance_transaction_id` | References the provider supplied. The second may be absent. |
| `status`, `provider_revision` | Provider values. Absent when not supplied. |
| `occurred_at`, `observed_at` | When the refund happened and when Alnico read it. Synthetic data uses the snapshot clock or `--as-of` for the second. |
| `channel`, `provider_event_id` | `provider_api` and null. An API read is not a webhook. |
| `revision` | Fingerprint of the refund content. |
| `action` | `import` or `conflict`, as first stored. |
| `revision_state` | `stale` for an older revision. `unverified` when an older plan could not prove the order. Absent otherwise. |
| `conflict` | True on every revision of a disputed refund. Absent otherwise. |

## Input

Unknown fields are errors. Timestamps are RFC 3339 with an explicit offset and at most nine fractional digits. Windows include `start` and exclude `end_exclusive`.

**Request.** See the [example](../testdata/payout-17/request.json). It has no version field. Every 1.x release accepts this shape.

| Field | Value |
| --- | --- |
| `scope` | The four fields of `ALNICO_SCOPE`. |
| `resource` | `refund`. |
| `time_field` | `occurred_at` for synthetic data. `created_at` for Stripe. |
| `start`, `end_exclusive` | The window. Stripe needs whole seconds and an end in the past. |

**Inventory.** See the [example](../testdata/payout-17/inventory.json).

| Field | Value |
| --- | --- |
| `schema_version` | `inventory/1`. |
| `scope`, `captured_at` | Whose records these are and when you took them. |
| `coverage` | `resource`, `start`, `end_exclusive` and a `status` of `complete` or `incomplete`. |
| `rows[]` | Each row has `scope`, `record_id`, `kind`, `amount_minor`, `currency` and `source`. |

- `kind` is `refund`, `sale` or `fee`. Only refunds are compared.
- `source` is `webhook`, `provider_api` or `fee_file`. A webhook row also needs `provider_event_id`. `observation_id` is optional.
- `amount_minor` runs from 0 to 9,007,199,254,740,991. `currency` is `USD`.

| Limit | Value |
| --- | --- |
| Request or plan | 4 MiB |
| Inventory or payout report | 64 MiB |
| Pages in one plan | 1,000 |
| Refunds in one plan | About 25,000. The 4 MiB plan limit applies first, so longer IDs lower this. |

## Database

Alnico is tested on PostgreSQL 16 only. Apply [001_recovery.sql](../db/001_recovery.sql) and [002_cursor_expiry.sql](../db/002_cursor_expiry.sql) as an administrator, then connect as `alnico_app`. The bootstrap creates two cluster roles. Alnico refuses roles that bypass row-level security. Use the CLI to read results, because the tables can change between releases.

- Preview and export wait for open serializable writers anywhere on the same PostgreSQL server. Set `statement_timeout` in the connection string to limit the wait. A timeout exits 5.
- A rejected statement exits 2 and prints its SQLSTATE. Codes `42P01` and `42703` usually mean a missing migration.

## Choose an overlap

Alnico has no default lookback and no scheduler. A window selects refunds by when they occurred or were created. It cannot show that an older refund changed. Start each window early enough to include refunds that may still change or appear late.

For example, if refunds in your account can change for up to 10 days, a scan ending on 15 March 2026 should start by 5 March. That number is an illustration. Measure the longest delay you see and add a margin.

- Overlap is safe. A stored revision counts under `repeats` and is never imported twice.
- Each distinct window keeps its own checkpoint. Preview the same window again to continue its count.
- A change outside the window stays invisible. No field reports it.
- Without a provider revision, a changed refund becomes a conflict. Stripe supplies none, so an ordinary move from `pending` to `succeeded` is a conflict once both have been read.

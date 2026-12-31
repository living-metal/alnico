# Install, upgrade and recover

Keep a backup of the database, the original plan and inventory, the approved digest and the exact provider snapshot together. Protect them as private operator data. The database includes continuation cursors. Do not paste them into tickets or logs. The [reference](reference.md) defines each exit code and field named here.

## Install, upgrade or restore

| State | Operator action |
| --- | --- |
| Empty PostgreSQL 16 installation | Run both migrations in order as described in the [operator guide](../README.md). Use the application role for scans. |
| Schema 001 with a paused synthetic run | Stop writers. Take a backup. Apply only `db/002_cursor_expiry.sql` with `psql -v ON_ERROR_STOP=1` as the migration administrator. It preserves the plan, page receipts and checkpoints. Verify the exported prefix before resuming. |
| Schema 002 | No further migration. Resume an approved plan/1, plan/2 or plan/3 with its original inputs and run ID. An older plan can lack ordering evidence for numbered repeats. See `revision_state` in the [reference](reference.md#evidence). |
| Restore | Stop writers and restore a full dump into a separate empty database with the same roles and grants. For a custom archive use `pg_restore --exit-on-error`. Upgrade schema 001 before opening it with this build. Compare the run ID, scope, committed pages, observations and checkpoint against the backup evidence. Switch only after verification. |
| Missing or inconsistent progress, failed migration or unexpected evidence | Stop. Preserve the failed database for inspection. Restore the known-good backup with the matching client. Never edit a checkpoint or plan to force resume. |
| Unsupported plan, changed connector or changed page | Keep committed evidence. Recover the matching version and inputs or preview the original window again and review its new digest. |

To go back to an earlier build, restore the backup taken before the upgrade. There are no down migrations.

## When a scan stops

Start with the exit code. Then read the report on stdout, if there is one.

| What you see | What it means | What to do |
| --- | --- | --- |
| Exit 5 | The database or provider was unavailable, the database was busy, another process is applying the same plan or a commit reply was lost. | Repeat the same command. Alnico checks the stored pages first. Until it finishes, treat the counts in the report as a minimum. |
| The process was killed or the machine restarted | Committed pages are safe. The page in progress is stored in full or not at all. | Repeat the same command with the original plan and inventory. An interrupted preview needs a new `--plan-out` path. An interrupted export needs a new directory. |
| Exit 4 | The provider data, checkpoint, inventory, clock, run ID or digest differs from the approval. | Check that you passed the reviewed inventory, `--as-of`, `--deny-until` and run ID. If you did, check `committed_pages`, preview again and review the new plan. Never reuse the old digest. |
| Resume fails on the same page every time | The provider may no longer accept the saved position. Neither v1 reader can tell an expired cursor from another rejected request, so this exits 2. | Preview the whole window again as a new run. Refunds already stored count as repeats. Keep the old run as partial evidence. |
| Exit 2 | The input, credentials or source need attention. | Fix the cause on stderr. An existing run stays resumable unless the provider page itself changed. |
| Exit 3 with `traversal_complete` false | You exported an unfinished run. | Keep the export as partial evidence. Resume the run, then export to a new directory. |
| Exit 3 with an `unknown` interval | The source could not prove that part of the window. | Do not treat it as empty. Preview the same window again once the source covers it. Stripe never proves coverage, so record the interval as unknown. |
| Exit 3 with an `unavailable` interval | The source denied access to that part. | Ask for access or another source. Keep the gap in your report. |
| Exit 3 with `conflicts` | One refund has revisions that disagree. | See below. |

## Review a conflict

Alnico keeps both revisions and never picks one. V1 has no command to settle a conflict. Every later scan that reads the refund reports it again and exits 3, even if the provider returns to the original value.

1. Export the run. Find the refund ID in `observations.json`. Each disputed revision has `conflict: true`.
2. Compare `status`, `amount_minor`, `sale_id`, `balance_transaction_id`, `provider_revision` and `occurred_at` with the provider's own record. One differing field is enough for a conflict. `observed_at` shows when each was read.
3. Record the decision, its owner and the evidence in the system that owns your review. Hematite is the planned home for this in Living Metal.
4. Count the refund at most once. A Beryl export leaves disputed refunds out, so account for them separately.

Do not edit or delete stored revisions to clear the exit code. That removes the evidence for the decision.

## Rehearsal scope

Run `mise exec -- python3 -B scripts/compatibility.py` from a clean checkout with Docker and full Git history. This starts a private PostgreSQL 16 container. The previous schema client comes from commit `ec29fdead1dc7d24ef9028229493e44cfb6f3519` (v0.1.0 work). It creates a two-page synthetic plan and exits after committing the first 100 refunds. The candidate compares the paused export before and after migration and after restoring the upgraded dump in another database on that cluster. Both runs must resume to the same 200 expected revisions. Generated IDs on the second page can differ. The first page must remain identical.

The previous client's strict JSON types must round-trip the basic synthetic manifest, report and observations. This does not establish compatibility with newer optional fields, Stripe, Beryl or payout files. The rehearsal also rejects freshly digested unsupported plans on an empty upgraded database and checks command output, errors, plans and evidence for test credential and cursor markers. Only the check results go into `dist/evidence/compatibility.json`. Backups, plans and provider snapshots stay in temporary storage.

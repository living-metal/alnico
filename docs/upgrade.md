# Recover a paused scan

Keep a backup of the database, the original plan and inventory, the approved digest and the exact provider snapshot together. Protect them as private operator data. The database includes continuation cursors. Do not paste them into tickets or logs.

| State | Operator action |
| --- | --- |
| Empty PostgreSQL 16 installation | Run both migrations in order as described in the [operator guide](../README.md). Use the application role for scans. |
| Schema 001 with a paused synthetic run | Stop writers. Take a backup. Apply only `db/002_cursor_expiry.sql` with `psql -v ON_ERROR_STOP=1` as the migration administrator. It preserves the plan, page receipts and checkpoints. Verify the exported prefix before resuming. |
| Schema 002, including v0.4.0 and v0.7.0 | No further migration. Resume an approved plan/1, plan/2 or plan/3 with its original inputs and run ID. An older plan can lack ordering evidence for numbered repeats. See [export limits](../README.md#stripe-test-mode). |
| Restore | Stop writers and restore a full dump into a separate empty database with the same roles and grants. For a custom archive use `pg_restore --exit-on-error`. Upgrade schema 001 before opening it with this build. Compare the run ID, scope, committed pages, observations and checkpoint against the backup evidence. Switch only after verification. |
| Missing or inconsistent progress, failed migration or unexpected evidence | Stop. Preserve the failed database for inspection. Restore the known-good backup with the matching client. Never edit a checkpoint or plan to force resume. |
| Unsupported plan, changed connector or changed page | Keep committed evidence. Recover the matching version and inputs or preview the original window again and review its new digest. For a confirmed expired cursor use `--rescan-of` with the same connector and a covering window. |

## Rehearsal scope

Run `mise exec -- python3 -B scripts/compatibility.py` from a clean checkout with Docker and full Git history. This starts a private PostgreSQL 16 container. The previous schema client comes from commit `ec29fdead1dc7d24ef9028229493e44cfb6f3519` (v0.1.0 work). It creates a two-page synthetic plan and exits after committing the first 100 refunds. The candidate compares the paused export before and after migration and after restoring the upgraded dump in another database on that cluster. Both runs must resume to the same 200 expected revisions. Generated IDs on the second page can differ. The first page must remain identical.

The previous client's strict JSON types must round-trip the basic synthetic manifest, report and observations. This does not establish compatibility with newer optional fields, Stripe, Beryl or payout files. The rehearsal also rejects freshly digested unsupported plans on an empty upgraded database and checks command output, errors, plans and evidence for test credential and cursor markers. Only the check results go into `dist/evidence/compatibility.json`. Backups, plans and provider snapshots stay in temporary storage.

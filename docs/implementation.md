# Alnico implementation plan through v1.0.0

Proposed for review · 28 December 2026 · [Product brief](../BRIEF.md) · [CI and releases](ci-cd.md)

The first useful result is a restartable import of one refund and a report showing which periods remain unknown. Build that path with local files and PostgreSQL before adding a provider account. Use a local HTTP server to test request failures. The CLI now supports the synthetic workflow described in the [operator guide](../README.md). The [v1 reference](reference.md) defines the supported contracts and replaces the proposals here where they differ. The sequence below records the proposed scope and acceptance tests.

## Brief review

| Gap in the starting brief | Proposed decision | Test that would expose a mistake |
| --- | --- | --- |
| “Missing locally” could cause another import on every run. | Compare against inventory and stored API revisions independently. | Reuse the original inventory. The same refund is absent, yet the second run inserts zero observations. |
| A supplied but partial inventory could imply a lost webhook. | Report absence only within the supplied file. Distinguish an omitted inventory from a valid empty one. | Omit the file, supply an empty file and supply an unreadable file. Expect initial import, comparison and input error respectively. |
| A checkpoint could be mistaken for proof of coverage. | Track progress, source visibility and coverage separately. | Reach the last page with day one denied. Preserve the gap in both the report and export. |
| A whole-run preview could imply an all-or-nothing import. | Approve a sequence of page outcomes. Each page is the unit of commit. | Change page two after preview. Retain page one, reject page two and identify the safe restart point. |
| A fresh fetch timestamp could turn a repeat into a new revision. | Use a stable comparison profile. Keep observed time as evidence. | Read identical content at different times. Preserve one stored observation and count the repeat. |
| The illustrative observation includes links a refund reader cannot discover. | Separate source fields from independently supplied membership and ledger references. | Remove the report. The refund remains valid and unassigned. No ledger reference appears by inference. |

## Payout 17

Use these hand-authored expectations for the first integration test. In the Living Metal workspace, use the hand-authored files under `payout-17/` and run `python3 payout-17/check.py` from the workspace root. That check validates inputs and arithmetic only. Keep the provider payload, client inventory and test assertions in separate files. The HTTP handler must never serve the expected outcome.

| Input or observation | Expected evidence |
| --- | --- |
| Request | `tenant_demo / test / synthetic / demo`, refunds, occurrence window `[2026-03-01T00:00:00Z, 2026-03-04T00:00:00Z)`. |
| Local inventory | Sale `ch_017`, USD 24.50 from a webhook. Fee `fee_017`, USD 0.75 from a separate fee file. No refund row. |
| Provider | Refund `rf_018`, USD 5.00 against `ch_017`. Occurred 2 March 2026 at 13:30 UTC. First seen 3 March at 09:00 UTC. No refund webhook in the baseline. |
| Preview | One absent object, one planned API observation, zero database writes. Safe checkpoint label stays at 14. |
| Interrupted apply | Before commit, observe 14 and no refund. After commit, observe 15 and exactly one stored API observation. Never expose a mixed pair. |
| Resume and overlap | Resume finishes without duplication. A new overlapping scan reads the object again, counts one repeat and adds zero observations. Neither path sends a delivery. |
| Export | Fixture alias `obs_018`, channel `provider_api`, null provider event ID and distinct occurrence and observation times. Runtime IDs may differ. |
| Supplemental evidence | Provider report assigns `rf_018` to `payout_17`. The separate ledger export identifies `row_431`. Keep source references scoped. |
| Downstream acceptance | Hematite counts the refund once. Provider and ledger totals remain USD 18.75 each against USD 18.70 at the bank. Case `ex_005` stays open for USD 0.05, cause unknown, zero postings. |

The API first reveals the refund **before the requested window closes**. With the clock at 3 March 09:00 UTC, leave the remaining 15 hours unknown even if pagination ends. Advance the fixture clock to the end and rescan with explicit source coverage before claiming the full window. The completed provider file has its own coverage. It cannot certify the earlier API scan.

Run the denied-day and late-webhook cases separately. In the first, mark 1 March unavailable and its contents unknown even when later days succeed. In the second, keep two independent origins for one scoped refund. The webhook cannot supply an event ID retroactively to the API observation.

## Contracts to settle first

### Identity and input

- **Scope** consists of tenant, environment, provider and account. Require every dimension on records and validate each against the request. Materialize inherited scope on rows when adapting the original fixture. Reject mixed files before fetching.
- **Object identity** adds resource kind and provider record ID. **Observation identity** belongs to a producer and channel. A receipt, API result and ledger row each retain their own ID and time. Never key a join by an amount.
- **Revision identity** adds a comparable provider revision when available. Otherwise use a versioned digest of canonical business fields such as status, amount, currency, occurrence time and sale reference. Exclude retrieval time, page order, request IDs and supplemental links. A digest establishes equality only. Keep incomparable changes as conflicts. Flag differing content under a reused revision.
- **Scan identity** includes scope, resource, connector and API versions, time field, normalized bounds, filters, sort and pagination settings. A fresh scan has its own ID and checkpoint even with the same query. Preserve revision uniqueness across scans. Resume requires an exact match.
- **Inventory** is a versioned file with scope, capture time, declared resource/window coverage and typed rows with source references. Compare only relevant kinds. Retain distinct origins, reject inconsistent reuse of an observation ID and never turn a missing local row into proof of provider behavior.
- **Money and time** follow the Beryl candidate. For numeric JSON accept integer magnitudes from 0 through 9,007,199,254,740,991 in a supported currency. Reject fractional, negative and out-of-range inputs before conversion. Preserve source precision and explicit offsets. Reject ambiguous bounds and unsupported precision. No rounding or cross-currency comparisons.

### Operator contract

Proposed command sequence for a local, preconfigured database and synthetic source. The third command is needed only after interruption.

```sh
alnico sync --provider-dir provider --request request.json --inventory inventory.json --preview --plan-out plan.json
alnico sync --provider-dir provider --apply plan.json --expect-digest PLAN_DIGEST --inventory inventory.json
alnico sync --provider-dir provider --resume RUN_ID --plan plan.json --inventory inventory.json
alnico export --run RUN_ID --out evidence/
```

Require one explicit mode. Never fall through from an invalid preview to apply. The request carries source selection and query fields. Return the run ID in the first apply response and allow lookup by scoped plan digest when the response is lost. Resolve credentials separately at runtime. Reject an unexpected inventory, missing required inventory or mismatched fingerprint. Pass the digest recorded at review separately from the plan file. Recompute it at apply and reject a mismatch before creating a run. A plan describes proposed changes. It grants no access rights. Revalidate the caller’s scope and source before every write.

| Output | Minimum contents |
| --- | --- |
| Plan | Plan ID, format version, normalized query, inventory fingerprint or explicit absence, initial checkpoint revision, ordered page summaries, expected actions, coverage limits and plan digest. |
| Report | Run ID, scope, query, plan digest, as-of time, completion state, safe checkpoint label, committed pages, counts by inventory result and action, conflicts, uncovered intervals and next step. |
| Export | Versioned manifest with scope, query, coverage, source versions and file digests. Include committed observations, explicit links, conflicts and the run report. Preserve partial status on incomplete exports. |

Keep JSON on stdout and diagnostics on stderr. Return success only for a completed command with no outstanding gaps or conflicts. Distinguish invalid input, partial coverage, conflict, stale plan and retryable interruption with stable machine codes. Preserve all reasons when several apply. Export a partial report even when returning a nonzero status. Never expose secrets, raw responses or opaque cursors.

### Preview, apply and resume

1. **Preview** reads inventory and current store state without writing a run, checkpoint or observation. Simulate earlier pages in memory so a duplicate on page two has the correct planned action. Include a versioned digest of each page’s ordered object identities, revisions, planned actions, visibility limits and continuation state. Exclude volatile transport fields. Bound plan size and fail visibly if a limit is exceeded.
2. **Apply** validates the plan and input fingerprints. Persist the run ID and plan digest before fetching work. Bind retries of the same scoped approval to that run. A new preview issues a fresh plan ID even when the query is identical. Fetch outside the transaction. Compare the next page and recompute its proposed effects. If the page changed, stop before writing it and report the committed prefix.
3. **Commit** in one transaction. Lock or conditionally update the checkpoint at the expected revision. Recheck affected identities under concurrency and enforce unique scoped revision keys in PostgreSQL. Persist observation or conflict evidence, page counts, coverage deltas and the successor checkpoint together. Roll back on any disagreement. A duplicate page cannot advance the same checkpoint twice.
4. **Resume** loads durable progress by run ID and the original plan digest. After a lost commit response, check the committed page record before retrying. Continue only the uncommitted suffix. Reconstruct cumulative counts from committed pages. Repeating a finished resume returns the prior result.
5. **Replan** after incompatible drift or cursor expiry. Preserve the earlier run and its unresolved intervals. Start a fresh bounded scan covering the unresolved region plus explicit overlap, reusing stored revision identities. Never jump silently to the latest cursor.

### Coverage

Fix an upper visibility bound at preview. Apply cannot widen it just because time has passed. If visibility shrinks, stop and replan. Partition the requested window into non-overlapping half-open intervals. Record the evidence and as-of time for each. A covered interval needs documented source visibility, successful traversal and no unresolved gap. Mark known exclusions unavailable with a reason. Keep an unproven range unknown. Both prevent full coverage. When a failed page cannot be mapped to a narrower range, conservatively mark the whole unproven portion unknown.

Report pagination completion separately. Empty pages, the newest record’s timestamp and checkpoint advancement alone prove no time range. Do not combine different accounts, resources, time fields or incompatible connector semantics. A rescan can resolve a previous gap only with new supporting evidence. Preserve the original report.

## Implementation sequence

Each item is a proposed reviewable change. Start with 1.1. After the contract tests pass, the reader and database can proceed independently. Join them for preview before enabling writes. Finish the failure tests before trusting a real adapter. Keep release targets provisional until their tests pass.

### 1. v0.0.1 · Establish the recovery contract

1. **1.1 · Freeze inputs and expected results.** Add `testdata/payout-17/` with the request, inventory, synthetic pages and separate expected outcomes. Preserve the original `example/1` refund as a migration input. Adapt the shared scenario’s top-level scope and currency into the inventory. Add a fixture test that varies tenant, account, start and exclusive end independently. Run it from a standalone clone without sibling repositories.
2. **1.2 · Validate typed inputs.** Add Go types and parsers in `internal/contract` and `internal/inventory`. Test omitted, empty, malformed and mixed inventories, currency and integer boundaries, time precision, unsupported versions and scoped ID collisions. Report the offending field.
3. **1.3 · Classify without I/O.** Implement pure comparison and interval functions in `internal/recovery`. Table-test initial import, present object with no API evidence, absent repeat, local-only object, same-value distinct IDs and incomplete windows. Pin example plan and report JSON.

**Exit test.** A single fixture yields one inventory absence, zero proposed additions and one unknown interval when the store already has the API revision. Removing the stored revision changes only the write decision.

### 2. v0.1.0 · Recover the first refund

1. **2.1 · Read bounded pages.** Build a read-only adapter in `internal/provider` with an injected clock for the synthetic snapshot. Test visibility before and after 09:00 UTC, explicit denial of day one, cursor progression and scope validation. Reject malformed pages as a unit.
2. **2.2 · Add durable state.** Introduce PostgreSQL migrations, distinct migration and application roles, scoped observations and revisions, runs, checkpoints and committed page records. Enforce isolation on reads and writes. Add a required PostgreSQL service test to the existing `Verify Alnico` job. Fail when the database is unavailable. Test rollback and uniqueness using the application role.
3. **2.3 · Wire preview.** Connect CLI inputs, store reads and the planner. Compare database contents before and after success and failure. Run preview with read-only database permissions. Test a modified plan file and drift in inventory, query, checkpoint and the second page.
4. **2.4 · Apply and resume.** Implement the transaction protocol and recover from process termination on either side of commit. Add a repeatable local demo with a seeded checkpoint. Keep interruption hooks test-only.
5. **2.5 · Export the result.** Write the run report, coverage and versioned observations. Validate them against the independent expectations. Reproduce the result from an empty database without Bronze or a paid account.

**Exit test.** Run the Payout 17 matrix above. Compare the stored state after each interruption with the expected pair. Reject a successful run that silently lost a gap or sent a delivery.

### 3. v0.4.0 · Make retries and overlap safe

1. **3.1 · Bound failures.** Add explicit request timeouts, retry budgets and response limits. Honor provider delays within the budget. Exercise rate limits, timeout, repeated and cyclic cursors, invalid cursors, empty nonterminal pages and an invalid final row. Retain the safe checkpoint on failure.
2. **3.2 · Preserve revisions.** Test duplicates across page boundaries, changed ordering, late arrivals, old revisions, unknown revision order and a late webhook. Keep conflicts durable, visible in exports and stable on a repeat. Require a new preview when effects drift.
3. **3.3 · Race writers.** Synchronize two database clients at the same checkpoint, then two overlapping scans at different checkpoints. Assert one advance per expected revision and one stored copy per API revision. Exercise identical IDs across tenants, environments, providers and accounts. Test missing scope and cross-scope export attempts.
4. **3.4 · Recover lost replies.** Drop the database connection around commit. Reconstruct progress from committed page records, verify counts and prove a resumed run agrees with an uninterrupted scan. Exercise a wider rescan after a cursor expires.

**Exit test.** Run the failure suite under the race detector against PostgreSQL. Every failed page has a diagnostic and safe next action. Neither losing writers nor retries create extra observations.

### 4. v0.7.0 · Prove the first external adapter

1. **4.1 · Pin the connector.** Record one Stripe API version, test-mode scope, endpoint, filter precision, pagination, error mapping and unsupported behavior. Build offline HTTP expectations first. Restrict the adapter to the configured provider origin and read-only endpoints. Reject redirects and cap response sizes. Reject unexpected accounts, modes and response shapes. Keep optional account checks separate from CI.
2. **4.2 · Read refunds.** Use the [refund creation filter](https://docs.stripe.com/api/refunds/list) and [cursor pagination](https://docs.stripe.com/api/pagination). Test newest-first order, tied timestamps, exact boundaries, `starting_after`, `has_more` and a status change on an older refund. State which older objects require a wider scan. Never promise a history of transitions.
3. **4.3 · Attach evidence.** Accept one pinned, supplied [automatic payout report](https://docs.stripe.com/reports/payout-reconciliation) format. Test a unique scoped membership link, missing report, mismatched scope, ambiguous link and unsupported payout type. A balance transaction ID alone does not establish a payout. Preserve the refund in every valid unassigned case.
4. **4.4 · Exercise consumers.** Pin the Beryl candidate and run migration and round-trip tests. Compare hand-authored and Bronze-derived inventory with the fee supplied separately. Show that attaching the API evidence to Hematite leaves the provider total unchanged. Use fixture consumers if needed and label those results separately.

**Exit test.** A clean offline run passes the connector cases and names the exact versions exercised. Unknown payout membership stays unknown. The support matrix distinguishes simulated, account-tested and unsupported behavior.

### 5. v1.0.0-rc.1 · Rehearse failure and upgrade

1. **5.1 · Build the restart matrix.** Generate 10,000 deterministic records on 100 pages. Independently derive the expected scoped revision set. Establish a clean scan. Starting from isolated state each time, terminate the process once before and once after each page commit, including the final page. Restart against the same database for that case.
2. **5.2 · Compare results.** Require 200 of 200 completed comparisons. Check identities, revisions, amounts, currencies, source links, counts, terminal progress, coverage and zero side effects. Normalize generated IDs and run times only. Compare stable stored evidence across retries. Publish each fault point, verdict, duplicate count, uncovered ranges and elapsed time. Missing cases fail.
3. **5.3 · Rehearse operations.** Test a clean install, upgrade from the previous supported schema with a paused run, backup restoration and refusal of incompatible plans. Exercise connector drift, secret redaction and old export readers. Document whether each paused run resumes or needs a fresh preview.
4. **5.4 · Prepare release automation.** Keep a small restart subset on every PR. Run the full matrix against the candidate commit and retain the report. Rehearse the candidate from its commit using manual snapshots. The [workflow](../.github/workflows/ci.yml) distinguishes RC prerelease drafts from stable drafts. Test both paths and invalid tags before pushing any RC tag.

**Exit test.** Attach the full matrix and compatibility results to one identified commit. Block promotion on a mismatch, a missing result or a failed migration. Repeat affected gates after any change to the candidate.

### 6. v1.0.0 · Ship a reproducible operator path

1. **6.1 · Freeze supported surfaces.** Document CLI modes and exit codes, input and export schema versions, connector constraints, database requirements, upgrade paths and fallback procedures. Confirm the product and command names before promising long-term compatibility.
2. **6.2 · Test the distributed build.** From a clean installation, verify the archive checksum and binary metadata. Reproduce preview, interruption, resume, overlap, denied day and export using the operator guide alone. Record which platforms were built and which were executed.
3. **6.3 · Review and publish.** Match the release commit to the passing candidate evidence. Review dependencies, licenses, security findings, migration notes and supported versions before tagging. Verify the draft archives and release notes before manual publication.

**Exit test.** A second operator can recover the refund, explain what remains unknown and safely resume after interruption without reading the source. No release claim exceeds the recorded tests.

## Dependency and decision log

| Decision | Proposed default | Revisit when |
| --- | --- | --- |
| Beryl adoption | Keep `example/1` unchanged and test a migration to a pinned candidate. Keep Alnico’s plan and checkpoint formats private to Alnico. | Before freezing the public export, require agreement on identity, exact money and scope. Avoid a circular dependency on Beryl’s final tag. |
| Adjacent products | Keep a local inventory, deterministic server and independent expected output. Add Bronze, Lamprum and Hematite one boundary at a time. | Claim interoperability only for product versions actually run together. |
| Scheduled lookback | Require an explicit bounded window. No automatic scheduler in v1. | Measure late visibility and missed changes on synthetic and connector cases before proposing a default. |
| Stripe support | Target test-mode refunds and one supplied report format. Label both experimental in v1, because only simulated responses have been tested. Keep production credentials and writes out of scope. | Require an account-backed read before removing the label. |
| Beryl export | Label `--beryl` experimental in v1. | Beryl publishes a candidate that Alnico can validate against. |
| Exit codes | Split temporary failures (5) and outdated approvals (4) from other failures (2) before v1 fixes their meaning. | A script needs to tell apart two failures that share a code. |
| Names | Alnico for the product and `alnico` for the command. Confirmed by the maintainer on 30 December 2026. | A trademark review finds a conflict before v1.0.0 is published. |
| Approval scope | Stop on a changed page and preserve prior commits. | If operators need atomic approval across an entire moving window, evaluate a staged snapshot separately before changing the commit contract. |

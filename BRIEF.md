---
name: Alnico
portfolio: Living Metal
repo: https://github.com/living-metal/alnico
domain: livingmetal.dev/alnico
repo_status: active
priority: P1
---

# Project brief — Alnico, resumable provider sync and backfill

Living Metal · P1 · Flagship · Go, PostgreSQL and read-only provider adapters · 28 December 2026

## Summary

After a webhook outage, an engineer needs to know which provider records are absent from the local inventory, which can be recovered and which periods remain uncertain. Alnico previews the differences and imports provider observations in resumable pages. A repeat read of the same refund revision leaves one stored API observation.

**Status.** The CLI supports synthetic USD refund preview, apply, resume and export with PostgreSQL. The Stripe test-mode reader, payout links and Beryl export are experimental. See the [v1 reference](docs/reference.md) for supported contracts and the [implementation plan](docs/implementation.md) for the remaining release work.

## Goals and non-goals

**Goals**

- Inspect one account, resource and bounded period through a read-only provider adapter.
- Compare the result with a supplied inventory or run an initial import without one.
- Preview writes and conflicts. Show which changes committed after an interruption.
- Export scoped observations, their sources and the limits of coverage.

**Non-goals**

- Creating receipts, replaying webhooks, sending deliveries or changing provider state.
- Reconstructing every event or historical version from a list of current objects.
- Deciding settlement, changing a ledger or assigning a cause to a discrepancy.
- Running a hosted scheduler, dashboard or general connector marketplace in v1.

## Users and use cases

| User | Question the run report must answer |
| --- | --- |
| Payments engineer | Which provider objects are absent from this inventory? |
| Migration engineer | Where can I resume safely and what did the retry add? |
| Finance operations analyst | Which periods and resource types remain uncertain, and why? |

## MVP scope and the checkpoint contract

Start with a paginated synthetic refund API and an optional inventory file. Require tenant, environment, provider, account, resource, time field and a half-open window `[start, end)`. Reject mixed scopes. Never compare currencies or infer identity from matching amounts. Keep amounts as non-negative integer minor units with currency.

Report three independent results. A refund can still be missing from yesterday’s inventory after Alnico has imported it. The same scan can also have an uncovered day.

| Question | Result | Consequence |
| --- | --- | --- |
| Is the object in the supplied inventory? | Present, absent or no inventory supplied | Match on scoped object identity. Absence says nothing about whether a webhook was sent. |
| What would Alnico write? | First observation, repeat, newer revision, stale revision or conflict | Preserve the origin. Add no duplicate on a repeat. Keep conflicting evidence for review. |
| What history did the source expose? | Covered, unavailable or unknown intervals | Show limits even after the last readable page. An incomplete source cannot support a final match. |

A local refund without an upstream counterpart remains unconfirmed. Never delete it. Sale and fee rows provide context and fall outside a refund-only comparison.

**Outputs.** Return a versioned plan, a run report and a portable observation export with coverage. Include safe checkpoint labels and unresolved conflicts. Keep raw cursors inside the store. A preview may write its requested output file but makes no durable database changes.

### Demo to build first

Use the [Payout 17 scenario](docs/implementation.md#payout-17) with a synthetic provider and a hand-authored inventory. Sale `ch_017` arrived by webhook. Fee `fee_017` came from a separate file. A proposed CLI preview reads the scope and bounds from a request file.

```text
$ alnico sync --provider-dir provider --request request.json --inventory inventory.json --preview --plan-out plan.json
scope           tenant_demo / test / synthetic / demo / refunds
window          [2026-03-01T00:00:00Z, 2026-03-04T00:00:00Z)
inventory       rf_018 absent    USD 5.00    provider_api
coverage        unknown from 2026-03-03T09:00:00Z to window end
plan            1 import / 0 deliveries
checkpoint      14 unchanged
```

1. Compare the store before and after preview. Verify zero writes, including checkpoints and run history.
2. Apply the plan. Stop immediately before the page commit. Restart at 14 with no partial observation.
3. Commit the refund and checkpoint 15 together. Stop after commit but before acknowledging success. Resume and show one observation `obs_018`, a null event ID and zero deliveries.
4. Re-read the overlap against the unchanged inventory. Report one absent object and zero new imports. In a separate variant, link a late webhook to the same refund without replacing the API source.
5. Deny access to the first day. Show the exact gap even after all readable pages finish. Keep the payout reference tied to separate membership evidence.

## How resumption works

Partition checkpoints by scope, resource, connector semantics and canonical query including bounds. Cursors are opaque. The labels 14 and 15 belong to the demo. Starting a new bounded scan must preserve the existing observation history.

Fetch outside the database transaction. Validate scope and compare the page with the approved plan. Within one PostgreSQL transaction, recheck checkpoint and identity state, record the page outcome, write observations or conflicts and advance the checkpoint and coverage together. Reject stale writers. After an uncertain commit, inspect durable progress before retrying.

Approval covers the reviewed sequence of page changes. Stop before a changed page, report any earlier commits and require a fresh preview for the remainder. On cursor expiry, preview a new bounded scan with overlap. Keep any unresolved gap visible.

Use a scoped object key and a provider revision or a versioned comparison of business fields. Fetch time cannot create a revision. Keep earlier evidence. When the source cannot order different values, report a conflict. Track observation time separately from occurrence time.

### First real connector

After the synthetic proof, target one Stripe test-mode refund reader. Pin the API version and rehearse [refund listing](https://docs.stripe.com/api/refunds/list) and [pagination](https://docs.stripe.com/api/pagination) offline. The creation window answers when a refund was created. It cannot establish that every subsequent status change was seen.

Require an explicit source link for payout membership. Support a supplied [payout reconciliation report](https://docs.stripe.com/reports/payout-reconciliation) for eligible automatic payouts. Leave membership unknown without adequate evidence. Hematite owns the settlement comparison.

## Architecture and tech stack

```text
read-only provider → bounded page → validate and normalize → compare with inventory and store
                                                            ├─ preview → plan file
                                                            └─ apply   → PostgreSQL
                                                                         └─ report and export
```

| Layer | Choice | Purpose |
| --- | --- | --- |
| Operator surface | Go CLI with versioned JSON output | Run locally or from an existing scheduler. |
| Source | Read-only list adapter and separate membership input | Expose time, ordering, retention and linkage limits. |
| Storage | PostgreSQL transactions and checkpoint revisions | Coordinate restart and competing writers. |
| Contracts | Beryl-compatible observations and scoped references | Keep each origin distinct. Pin a tested candidate before claiming compatibility. |
| Inventory | File first, optional Bronze export | Make recovery usable without other Living Metal services. |
| Testing | Local HTTP server, injected clock and real PostgreSQL | Reproduce outages, changing pages and interrupted commits. |

### Failure tests

Exercise timeout, rate limit, repeated cursor, malformed object, account mismatch and stale approval. Bound retries. Never advance past an unsafe page. Compare persisted results with an independently specified expectation and an uninterrupted run.

## Zero-cost operations plan

- Run the first demonstration locally on synthetic data. Require no paid account.
- Keep small fixtures and expected reports in Git. Generate the scale corpus deterministically.
- Keep credentials, raw responses and sensitive cursors out of logs, plans, reports and exports. Label optional account tests separately.

## Milestones and roadmap to v1.0.0

| Target | Work | Exit evidence |
| --- | --- | --- |
| v0.0.1 | Define scope, inventory, identity and coverage. | One absent refund, one repeat and one unknown interval coexist in a fixture. |
| v0.1.0 | Build the synthetic preview, apply, resume and export path. | Checkpoint 14 advances to 15 once across both interruption cases. |
| v0.4.0 | Handle overlap, revisions, pagination failures and concurrent writes. | Stale writers lose safely. Conflicts and incomplete coverage survive restart. |
| v0.7.0 | Add the Stripe test-mode reader and explicit payout links. | Pinned offline cases preserve supported links and leave unsupported membership unknown. |
| v1.0.0-rc.1 | Rehearse compatibility, upgrades and restart at scale. | Publish all 200 restart outcomes, connector limitations and migration results. |
| v1.0.0 | Verify the release candidate and operator path from clean installations. | Reproduce the demo, verify archives and document supported versions and recovery procedures. |

## Success criteria and portfolio signals

**v0.1.0.** A fresh installation can preview, import, interrupt, resume and export the refund using files and a local provider. No deliveries occur. A missing day remains visible.

**v1.0.0.** Scan 10,000 synthetic records across 100 pages. Interrupt immediately before and after each page commit in separate runs. Require all 200 resumed runs to agree with the expected records, revisions, progress and coverage. Publish uncovered ranges, duplicate counts and elapsed time. Block release on skipped records, duplicate observations, scope leaks, hidden gaps or unrequested side effects.

## Risks and open questions

| Risk | Evidence required before expanding support |
| --- | --- |
| Objects move during pagination. | Show overlap recovery and a late change outside the lookback that stays uncertain. |
| The provider silently narrows history. | Report the supported bounds and leave unverifiable intervals unknown. |
| A preview becomes stale. | Change one input or page and prove that unapproved changes cannot commit. |
| An external contract changes. | Replay old fixtures and publish the precise reader and export versions tested. |

**Open question.** How far back should a scheduled scan overlap? Measure late arrivals per connector. Require an explicit lookback until the evidence supports a default. Document how to request a wider scan.

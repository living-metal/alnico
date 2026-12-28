---
name: Alnico
portfolio: Living Metal
repo: https://github.com/living-metal/alnico
domain: livingmetal.dev/alnico
repo_status: proposed
priority: P1
---

# Project brief — Alnico, resumable provider sync and backfill

Living Metal · P1 · Flagship · Go, PostgreSQL and read-only provider adapters · 16 December 2026

## Summary

Alnico answers the question an engineer faces after a webhook outage. Which provider records can we recover, what did the local system miss and which intervals are still uncertain? The first useful run finds a $5.00 refund in provider history, previews the change and imports it exactly once across an interrupted backfill.

**Problem.** A dashboard shows that the receiver is healthy again. That says little about yesterday’s gap. The provider lists refunds by object, the receiver logs events and a provider may expose only part of its history. Blindly replaying everything risks repeating downstream actions. Skipping to the latest page can leave a permanent hole with a reassuring green status.

## Goals and non-goals

**Goals**

- Inspect a bounded range of provider history through a read-only API or report adapter.
- Compare records against a local inventory from Bronze, another receiver or a file.
- Preview additions and conflicts before committing an import. Preserve its source and coverage limits.
- Resume after interruption and account for late arrivals, changed objects and overlapping runs.

**Non-goals**

- Creating synthetic signed receipts, replaying webhooks or triggering downstream deliveries.
- Assuming the provider exposes every historical event or preserves prior versions of an object.
- Deciding the expected deposit, posting corrections or writing to the provider.

## Users and use cases

| User | Use case |
| --- | --- |
| Payments engineer | Find records absent from the local inventory during an outage. |
| Migration engineer | Import a bounded account history into a fresh installation with no Bronze dependency. |
| Finance operations analyst | Inspect which periods and object families a recovery actually covered. |

## MVP scope and the checkpoint contract

Build one end-to-end v0.1.0 adapter against a synthetic, paginated refund API. Accept a local inventory file with scoped object IDs and observation references. Require explicit tenant, environment, provider, account, resource type and a half-open time window. The selected adapter must declare what its time filter means.

| Condition | Classification | Commit behavior |
| --- | --- | --- |
| An upstream object is absent from a supplied inventory. | Missing locally | Append a provider observation with the source record ID. |
| No inventory was supplied. | Initial import | Make no claim about whether a webhook was missed. |
| The same record and normalized revision already exist. | Already seen | Add no second business record. Count the repeat in the run report. |
| A comparable record has changed. | New revision or conflict | Preserve prior evidence. Require review if ordering is ambiguous. |
| A page cannot be read or the provider excludes part of the window. | Incomplete or unavailable | Expose the uncovered interval and retain the last safe resume point. |
| A local record has no upstream match. | Unconfirmed | Retain it. The absence alone gives no authority to delete it. |

**Outputs.** Produce a scoped plan, a run report with counts and time windows, a versioned observation export, the last committed cursor and unresolved conflicts. Redact credentials and sensitive cursor values. A preview produces a report for the caller and leaves the import store untouched.

### Demo to build first

Start with [Payout 17](../../payout-17/README.md). The local inventory has sale `ch_017` and a separate fee. The refund exists only on the synthetic provider. The checkpoint is at page 14. For a preconfigured test window, the proposed CLI shows the following preview.

```text
$ alnico sync --account demo --preview
scope           tenant_demo / test / synthetic / demo / refunds
checkpoint      14
missing         rf_018    USD 5.00    provider_api
plan            1 import / 0 deliveries
checkpoint      14 unchanged
```

1. Compare database state before and after preview. Show the unchanged cursor and zero observation writes.
2. Start the import and interrupt it just before commit. Restart at 14. The refund and checkpoint should either both be present after commit or both be absent after rollback.
3. Finish the page. Show checkpoint 15, one imported observation `obs_018`, null provider event ID and zero deliveries. The API observation follows the refund by 19 hours and 30 minutes.
4. Re-read the overlap. Report zero new refunds. In a separate variant, supply a late webhook with the same refund key. Retain the second source and link it to the existing object.
5. Make the provider decline access to the first day. Show the unavailable interval even when every readable page finishes successfully.

## How resumption works

Partition checkpoints by scope, resource, connector version and canonical query bounds. Keep upstream cursors opaque. The page numbers in the demonstration are labels for humans. A run that changes its account, time field, filter or connector semantics must establish a new checkpoint.

Read a page outside the database transaction. Normalize it with [Beryl](../Beryl/BRIEF.md) and validate its scope. Within a transaction, confirm the prior checkpoint revision, write observations and conflict records, and advance the checkpoint together. Reject a stale writer. A second worker can reload the committed state and recompute the page. On an invalid cursor, begin a new bounded scan with explicit overlap and the existing identity index.

Use a stable scoped object key plus a provider revision or a documented digest of comparable business fields. Exclude the current fetch time. Preserve old revisions and distinguish a stale page from a later correction where the source provides ordering. Where it does not, keep both candidates for review. Track the requested range, accessible range, successful pages and unresolved failures independently.

### First real connector

After the fixture adapter, target a pinned Stripe test-mode refund reader. Record the API version, pagination behavior and supported filters in the connector manifest. Rehearse [refund listing](https://docs.stripe.com/api/refunds/list) and [pagination](https://docs.stripe.com/api/pagination) against synthetic responses before any optional account test.

A refund lookup alone leaves payout membership uncertain. Require separate membership evidence, such as a supported [payout reconciliation report](https://docs.stripe.com/reports/payout-reconciliation) or a documented [balance transaction](https://docs.stripe.com/api/balance_transactions/list) link. Preserve the synthetic fixture’s explicit payout reference. Leave it absent for a source that cannot support the link. [Hematite](../Hematite/BRIEF.md) decides what can be compared.

## Architecture and tech stack

```text
provider reader → bounded page → normalize → compare local inventory
                                                  ├─ preview → plan
                                                  └─ commit  → observations
                                                             + checkpoint
                                                             + coverage
```

| Layer | Choice | Why |
| --- | --- | --- |
| Operator surface | Go CLI with machine-readable output | Run once locally or from a scheduler. |
| Source | Narrow list and report interfaces | Expose each connector’s actual time, ordering and retention limits. |
| Storage | PostgreSQL transactions and a checkpoint revision | Coordinate restart and concurrent runs without another queue. |
| Contracts | Beryl observations and scoped object references | Keep an API result distinguishable from a webhook. |
| Inventory | File reader first, optional Bronze export | Support teams with an existing receiver. |
| Testing | Go HTTP test server, injected clock and deterministic pages | Reproduce slow pages, repeated cursors and interrupted reads. |

### Failure tests

Inject a rate limit, a timeout, a repeated cursor and one malformed object. Bound retries and honor the connector’s delay instructions. Stop with a recoverable diagnostic when a page cannot be safely committed. Compare resumed results to a clean reference scan. Keep a separate test for a changed preview. If the page contents drift, require a refreshed plan before applying an approved preview.

## Zero-cost operations plan

- Use local PostgreSQL and the synthetic HTTP fixture in development and continuous integration.
- Store example reports, fixture digests and connector version information in Git. Keep provider credentials out of fixtures.
- Make any live test-mode verification optional and separately labeled. Publish only connector support that the recorded tests substantiate.

## Milestones and roadmap to v1.0.0

Estimate **10 developer-weeks** at 8–10 hours per week for one developer and a single initial provider family.

| Target | Work | Exit evidence |
| --- | --- | --- |
| Week 1 · v0.0.1 | Define scope, inventory and coverage. | A missing local object and an unknown interval have different outcomes. |
| Weeks 2–3 · v0.1.0 | Implement the synthetic reader, preview and atomic commit. | Page 14 advances once to 15 after recovery. |
| Weeks 4–5 · v0.4.0 | Handle overlapping scans, conflicting revisions and concurrent workers. | One committed state survives duplicate pages and stale writers. |
| Weeks 6–7 · v0.7.0 | Add pinned refund responses and report linkage. | A refund with no payout evidence remains unassigned. |
| Weeks 8–9 · v1.0.0-rc.1 | Test version drift, provider errors and restart at scale. | Publish a restart matrix and connector limitations. |
| Week 10 · v1.0.0 | Finish operator guidance, exports and distribution. | Reproduce the demo from a clean database using files alone as inventory. |

## Success criteria and portfolio signals

**v0.1.0 is done when** a preview leaves durable state unchanged, the import survives interruption and a repeat produces one stored refund with zero deliveries across the complete exercise.

**v1.0.0 release gate.** Scan 10,000 synthetic records across 100 pages. Interrupt immediately before and immediately after each page commit in separate runs. Require all 200 resumed runs to match the clean scan’s object and revision set. Publish uncovered ranges, duplicate counts and elapsed time. Fail the gate on a skipped object, a hidden unavailable interval or an unrequested side effect.

**What a hiring manager sees**

- A connector whose coverage claims are limited by the evidence it can read.
- A testable restart protocol with a measurable cost.
- A design for coordinating two sources without fabricating a webhook.

## Risks and open questions

| Risk | Mitigation |
| --- | --- |
| Records move during pagination. | Bound the scan, overlap windows and document the source’s ordering guarantees. |
| A provider silently narrows history. | Compare supported and requested windows and report the inaccessible portion. |
| A CLI shows a stale preview. | Bind approval to scope, checkpoint revision and a plan digest. |
| A revision key changes with every read. | Exclude transport metadata and test two equivalent responses fetched at different times. |

**Open question.** How far back should a scheduled scan overlap? Measure late arrivals on the synthetic corpus and the first supported connector. Make the resulting window configurable and explain what it cannot recover.

**Implementation references** · [Stripe refund list](https://docs.stripe.com/api/refunds/list) · [Pagination](https://docs.stripe.com/api/pagination) · [Beryl contract brief](../Beryl/BRIEF.md)

[Suite overview](../../living-metal-overview.md) · [Flagship build guide](../../flagship-build-guide.md) · [Payout 17](../../payout-17/README.md)

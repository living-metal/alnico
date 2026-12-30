# Payout 17 recovery fixtures

Run `go test -count=1 . ./internal/contract ./internal/provider` from the Alnico repository root with the Go toolchain installed. The tests check the synthetic files and boundary cases offline. They do not run an import or exercise a database.

These files adapt Living Metal’s hand-authored `payout-gap` v1, seed 17. All times are UTC. The request and inventory follow the [v1 reference](../../docs/reference.md#input). The other shapes serve the tests.

| File | Purpose |
| --- | --- |
| [Request](request.json) | Select refunds by occurrence time from 1 March 2026 at 00:00 through 4 March at 00:00, end exclusive. |
| [Inventory](inventory.json) | Carry the scenario scope and currency onto each row. The USD 24.50 sale came from a webhook and the USD 0.75 fee came from a file. Neither row establishes refund coverage. |
| [Before](provider/before.json) and [visible](provider/visible.json) | Two snapshots of the same query, one second apart. The USD 5.00 refund occurred on 2 March at 13:30 and first appears on 3 March at 09:00. Each snapshot ends pagination. |
| [Expected recovery](expected.json) | Independent assertions for the visible snapshot. Preview and rollback leave checkpoint 14 unchanged. A commit moves it to 15. An overlapping read adds zero observations. The final 15 hours remain unknown. |
| [Migration input](migration/refund.json) | Byte-for-byte copy of the shared `payout-17/refund.json` in the illustrative `example/1` format. It includes supplemental payout and ledger references that the refund API cannot establish. |

Serve only files under `provider/` when implementing the synthetic reader. Keep expected results and migration evidence outside the provider response. Checkpoint numbers and `obs_018` are fixture labels.

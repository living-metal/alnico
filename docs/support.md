# Alnico v1 support matrix

The latest v1 release is supported. Supported features follow the promise in the [reference](reference.md#what-v1-promises). Experimental ones can change in any release.

## Supported

| Boundary | Version and evidence | Limits |
| --- | --- | --- |
| Synthetic refunds | `synthetic-refunds/1`, Payout 17. The [demo](https://github.com/living-metal/alnico/blob/main/scripts/demo.sh) runs preview, apply, resume, overlap, a denied day and export from source and from an archive. | Synthetic USD only. |
| Restart | [200 process interruptions](https://github.com/living-metal/alnico/blob/main/docs/ci-cd.md#rehearse-and-release) over 10,000 refunds and 100 pages, compared with independent expectations. CI runs it on pushes to `main` and requires it for a release. | One interruption per run, synthetic data. |
| Upgrade and restore | [Compatibility rehearsal](upgrade.md#rehearsal-scope) from schema 001 with a paused run. | One previous client. No down migrations. |
| Database | PostgreSQL 16 in CI, the demo and both rehearsals. | No other version tested. |
| Platforms | Archives for Linux and macOS on amd64 and arm64. CI checks the metadata of all four and runs Linux amd64. | The other three are built. CI does not run them. |

## Experimental

| Boundary | Version and evidence | Limits |
| --- | --- | --- |
| Stripe test account | [API 2025-03-31.basil](https://docs.stripe.com/changelog/basil/2025-03-31/deprecate-subscription-current-period-start-and-end), `stripe-refunds/1`. Offline HTTP expectations and CLI tests with simulated responses. | No account-backed verification. No live, Connect, non-USD, expanded charges or refunds without a charge. |
| Payout membership | [payout_reconciliation.itemized.7](https://docs.stripe.com/reports/payout-reconciliation), supplied six-column CSV with scoped metadata. Offline fixtures only. | No report creation, automatic downloads, bank inference or manual payout assignment. |
| Beryl | [example/1](https://github.com/living-metal/beryl/blob/929a2d27f070b2e79cd307319f154519c8c53ac0/examples/observation-example.json) migrated in a test. Export candidate `beryl.observation/0.1` follows [Bronze's mapper](https://github.com/living-metal/bronze/blob/0f161792df52b9860b6eb61a8c86460cdaf09ec7/internal/ledger/beryl.go). | Beryl has no published candidate validator at this pin. Alnico tests its local reader and writer. No general-purpose legacy import. |
| Bronze | [Sale fixture](../testdata/payout-17/handoffs/bronze.json) generated with the Go mapper at `0f161792df52b9860b6eb61a8c86460cdaf09ec7`. | No running Bronze server or signature check. The USD 0.75 fee comes from a separate file. |
| Hematite | Fixture consumer of `synthetic-files/1` using the `exact-payout/1` example and [Hematite brief](https://github.com/living-metal/hematite/blob/778b3c92be66566851b8e0ab3947c059f7725da5/BRIEF.md). | No Hematite binary, ledger write or final settlement decision. |

## Reproduce offline

Run `mise exec -- make demo` for the synthetic CLI and candidate export. To include the database-dependent adapter and handoff tests, bootstrap a disposable PostgreSQL 16 instance as in the [operator guide](../README.md). Set `ALNICO_TEST_DATABASE_URL` to its application role URL and run `ALNICO_REQUIRE_DB=1 mise exec -- make test-race`. CI uses a local PostgreSQL service and synthetic responses. No Stripe account or sibling checkout is needed. For an optional account check, follow the separate Stripe test-mode instructions in the operator guide. Record the API version, UTC window, coverage and result separately. Keep keys and customer data private.

## Evidence boundaries

- The creation window selects objects by their original creation second. A refund created before that window can change from pending to succeeded without appearing in the next scan. Widen the window to include its creation. Content differences without revision ordering remain conflicts. A terminal page says nothing about missed transitions.
- The [Stripe Go client](https://github.com/stripe/stripe-go/blob/master/account/client.go) uses `GET /v1/account` for the key owner. The [refund object](https://docs.stripe.com/api/refunds/object) does not ordinarily carry an account or mode. Alnico checks the key type and owner, enforces the selected scope and rejects explicit mismatches. The CLI uses only the pinned HTTPS origin. Input files and stored plans cannot change it.
- The migrated example retains all three supplied references. Fresh API observations reference the sale and any stated balance transaction. An independent payout report stays in `payouts.json` under its own checksum. No API event, payout or ledger reference is invented.
- The Bronze sale uses the input from `TestMapBerylObservationSaleFeeAndRefund` with deterministic UUIDs ending 1 through 6 in declaration order. The fixture test explicitly maps that sandbox tenant, Stripe and `acct_demo` to the synthetic demo scope. It preserves the source observation and event IDs. This mapping exists only in the test.
- Payout 17 uses the independent provider, ledger and bank files. The API evidence annotates `rf_018` once. The provider and ledger both total USD 18.75. The bank shows USD 18.70. The USD 0.05 difference remains open and unexplained. The partial API scan cannot certify coverage of those files.

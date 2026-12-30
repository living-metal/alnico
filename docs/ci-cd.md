# CI and releases

## Checks before merge

[CI](../.github/workflows/ci.yml) runs on pull requests, pushes to `main` or `epic/**`, `v*` tag pushes and manual runs. It splits verification into parallel jobs and gates merge protection on a single aggregate check, **Verify Alnico**, which fails if any mandatory job fails, is cancelled or unexpectedly skips.

- **Formatting & Lint** checks module tidiness and integrity, formatting, `golangci-lint`, binary build and version output.
- **Automation** checks tool locks (`mise lock --check`), workflow lint (`actionlint`), shell lint (`shellcheck`) and Python helper unit tests.
- **Unit & Race Tests** runs non-database tests with `-race`.
- **PostgreSQL Integration** provisions PostgreSQL 16, applies the bootstrap SQL and runs the full `-race` suite under the application role (`ALNICO_REQUIRE_DB=1`).
- **Coverage** collects statement coverage against PostgreSQL 16, posts a per-package Markdown summary to the job summary and retains the HTML and raw profile in `coverage-<sha>` for 14 days.
- **Vulnerabilities & Secrets** runs `govulncheck` and `gitleaks git --redact`.
- **Dependency Review** runs on pull requests to block newly introduced high or critical vulnerabilities and report license changes for review.
- **CodeQL** analyzes Go and GitHub Actions on pull requests and branch pushes, uploading results to GitHub Code Scanning.
- **Fuzz Tests** runs all Go fuzz seed corpora under `-race` and executes a short mutation pass (`./scripts/fuzz.sh 5s`) across contracts, money validation, inventory, Stripe responses, payout CSVs, plans and coverage intervals.
- **Recovery** runs Payout 17 on a fresh database plus either the 6-case interruption subset (pull requests and non-RC epics) or the full 200-case interruption matrix and compatibility rehearsal (`main`, RC epics, manual runs and release tags).
- **Archive Verification** builds the four archives, checks `checksums.txt`, validates archive contents and `go version -m` build metadata (`GOOS`, `GOARCH`, `CGO_ENABLED=0`, `-trimpath`), checks host binary version and CLI exit codes, and runs Payout 17 from the installed archive against a fresh database.

[PR Conventions](../.github/workflows/pr-conventions.yml) checks the title and source branch on open, edit, update, reopen and ready for review. Pass metadata as quoted arguments. Treat titles and branch names as untrusted input.

CI uses no provider credentials. Pin every action by full commit SHA. Keep workflow-level `permissions: {}` and grant least-privilege permissions per job. Dependabot groups weekly Actions updates and Go minor and patch updates. Keep the [main ruleset](../.github/rulesets/main.json) in sync with job names (`PR Conventions` and `Verify Alnico`). When renaming a required check, run both names until the replacement has passed and the live rule has switched.

Locally, run `mise exec -- make demo` with Docker or set `ALNICO_TEST_DATABASE_URL` to an isolated, initialized application database and run `ALNICO_REQUIRE_DB=1 mise exec -- make ci`. Tests write data under random test scopes. Without either variable, database tests skip locally. Synthetic HTTP tests use loopback only.

## Nightly verification

[Nightly Verification](../.github/workflows/nightly.yml) runs daily at 04:17 UTC and on manual dispatch against `main`:

- **Extended Fuzzing** runs `./scripts/fuzz.sh 60s` (configurable via dispatch input) across every Go fuzz target.
- **Repeated Concurrency Tests** runs `go test -race -count=5 ./...` against PostgreSQL 16.
- **Vulnerability & Secret Rescan** reruns `govulncheck` and `gitleaks` against newly disclosed advisories.
- **Full Restart & Compatibility Rehearsal** runs `make candidate` and retains `nightly-recovery-<sha>` for 14 days.

## Rehearse and release

Use Python 3.9 or newer, Docker, the locked toolchain and full Git history. No provider credentials are needed.

- `mise exec -- make restart-subset` runs the clean reference and interrupts both sides of pages 1, 50 and 100. Pull requests run this subset. Results go to `dist/evidence/subset.json`.
- `mise exec -- make candidate` runs the clean reference, all 200 process interruptions and the [upgrade and restore rehearsal](upgrade.md). Run it on a clean commit. Inspect `dist/evidence/restart.json` and `dist/evidence/compatibility.json`. Run `python3 -B scripts/release.py verify` to check both against HEAD.
- `mise exec -- make verify-snapshot` builds local archives in `dist/snapshot/` and verifies checksums, binary metadata and Payout 17 installation. A manual CI run on the selected commit runs the full checks and uploads a snapshot for seven days. Even when dispatched on a tag, it cannot create a release.
- `mise exec -- make fuzz` runs all Go fuzz targets for `FUZZTIME` (default `5s`).
- `ALNICO_REQUIRE_DB=1 mise exec -- make coverage` generates `dist/coverage/coverage.html` and `dist/coverage/summary.md`.

The matrix generates 10,000 synthetic USD refunds with seed 17. Python independently hashes the input records in the pinned field order. Each case clones the empty migrated database and uses the same approved plan. The test process exits just before or after its assigned commit. A new CLI process resumes from that database. The harness checks durable progress, compares the clean and resumed exports to the same expected evidence and requires byte-identical exports across another resume. Only generated observation IDs can vary between databases. The observed time is fixed. Each case must preserve the final 15 unknown hours. A clean reference plus 200 distinct successes are required.

CI runs full checks automatically on pushes to `main` (so squash merges establish commit-bound evidence for the merged SHA), pushes to RC epic branches, manual runs and release tag pushes. The recovery artifact includes the commit SHA and is retained for 30 days. Full rehearsals check for a clean checkout at the start and end. Failed runs can leave `*.partial.json` for diagnosis. The release gate ignores these files.

After dependency and license review, tag a reviewed commit on `main`. Valid forms are `vX.Y.Z-rc.N` (N starts at 1) and `vX.Y.Z`, without leading zeros. The [tag ruleset](../.github/rulesets/release-tags.json) protects `v*` tags. A push checks ancestry, reruns the full gates and builds the four archives from the verified commit. It stages the exact reports that passed verification before compiling. Missing cases, different commits or a failed check block the draft. The write job checks the checksum file against the verification job, validates the archives and both reports and confirms their commit. It creates a **draft**, marking RC tags as prereleases. It executes no project code. Review the attached reports, archives, version metadata and notes before manual publication.

## Repository settings

[Merge settings](../.github/repository.json) match Bronze. The main ruleset requires a pull request, resolved threads, current checks from GitHub Actions and linear history. It blocks force pushes and deletion. Approval count is zero while there is one maintainer. Revisit this when another reviewer joins.

GitHub does not automatically apply the JSON files. Inspect the live rules with the GitHub CLI before changing them.

```sh
repo=repos/living-metal/alnico
gh api "$repo/rulesets" --jq '.[] | [.id, .name, .enforcement]'
gh api "$repo/rules/branches/main"
gh api "$repo/actions/permissions"
gh api "$repo" --jq '.security_and_analysis'
```

To reconcile an existing rule, use the ID for the matching name. Review the remote diff first. A PUT replaces that ruleset.

```sh
gh api --method PATCH "$repo" --input .github/repository.json
gh api --method PUT "$repo/rulesets/${MAIN_RULE_ID:?}" --input .github/rulesets/main.json
gh api --method PUT "$repo/rulesets/${TAG_RULE_ID:?}" --input .github/rulesets/release-tags.json
```

Keep full commit SHA pinning enabled under Actions settings, and keep Dependency Graph, Dependabot alerts, Dependabot security updates, secret scanning, push protection and private vulnerability reporting enabled under Security.

# CI and releases

## Checks before merge

[CI](../.github/workflows/ci.yml) runs on pull requests and pushes to `main` or `epic/**`, `v*` tag pushes and manual runs. **Verify Alnico** installs the locked toolchain and runs `make ci`. This checks module tidiness and integrity, formatting, Go lint, race tests, a build and version smoke test, tool locks, workflow and shell lint, known Go vulnerabilities and committed secrets. It also builds four archives and runs Payout 17 from the extracted Linux amd64 archive against a fresh database. CI uses no provider credentials.

[PR Conventions](../.github/workflows/pr-conventions.yml) checks the title and source branch on open, edit, update, reopen and ready for review. Pass metadata as quoted arguments. Treat titles and branch names as untrusted input.

Both checks have read-only repository access. Pin actions by full commit SHA. Dependabot groups weekly Actions updates and Go minor and patch updates. Keep the [main ruleset](../.github/rulesets/main.json) in sync with job names. When renaming a required check, run both names until the replacement has passed and the live rule has switched.

CI provisions PostgreSQL 16, applies the bootstrap SQL and requires integration tests under the application role. Locally, run `mise exec -- make demo` with Docker or set `ALNICO_TEST_DATABASE_URL` to an isolated, initialized application database and run `ALNICO_REQUIRE_DB=1 mise exec -- make ci`. Tests write data under random test scopes. Without either variable, database tests skip locally. Synthetic HTTP tests use loopback only.

## Rehearse and release

Use Python 3.9 or newer, Docker, the locked toolchain and full Git history. No provider credentials are needed.

- `mise exec -- make restart-subset` runs the clean reference and interrupts both sides of pages 1, 50 and 100. Pull requests run this subset. Results go to `dist/evidence/subset.json`.
- `mise exec -- make candidate` runs the clean reference, all 200 process interruptions and the [upgrade and restore rehearsal](upgrade.md). Run it on a clean commit. Inspect `dist/evidence/restart.json` and `dist/evidence/compatibility.json`. Run `python3 -B scripts/release.py verify` to check both against HEAD.
- `mise exec -- make snapshot` builds local archives in `dist/snapshot/`. A manual CI run on the selected commit runs the full checks and uploads a snapshot for seven days. Even when dispatched on a tag, it cannot create a release.

The matrix generates 10,000 synthetic USD refunds with seed 17. Python independently hashes the input records in the pinned field order. Each case clones the empty migrated database and uses the same approved plan. The test process exits just before or after its assigned commit. A new CLI process resumes from that database. The harness checks durable progress, compares the clean and resumed exports to the same expected evidence and requires byte-identical exports across another resume. Only generated observation IDs can vary between databases. The observed time is fixed. Each case must preserve the final 15 unknown hours. A clean reference plus 200 distinct successes are required.

CI runs full checks on pushes to RC epic branches, manual runs and release tag pushes. The recovery artifact includes the commit SHA and is retained for 30 days. Full rehearsals check for a clean checkout at the start and end. Failed runs can leave `*.partial.json` for diagnosis. The release gate ignores these files. Rerun on the merged commit before tagging. A squash merge changes the SHA.

After dependency and license review, tag a reviewed commit on `main`. Valid forms are `vX.Y.Z-rc.N` (N starts at 1) and `vX.Y.Z`, without leading zeros. The [tag ruleset](../.github/rulesets/release-tags.json) protects `v*` tags. A push checks ancestry, reruns the full gates and builds the four archives from the verified commit. It stages the exact reports that passed verification before compiling. Missing cases, different commits or a failed check block the draft. The write job checks the checksum file against the verification job, validates the archives and both reports and confirms their commit. It creates a **draft**, marking RC tags as prereleases. It executes no project code. Review the attached reports, archives, version metadata and notes before manual publication.

## Repository settings

[Merge settings](../.github/repository.json) match Bronze. The main ruleset requires a pull request, resolved threads, current checks from GitHub Actions and linear history. It blocks force pushes and deletion. Approval count is zero while there is one maintainer. Revisit this when another reviewer joins.

GitHub does not automatically apply the JSON files. Inspect the live rules with the GitHub CLI before changing them.

```sh
repo=repos/living-metal/alnico
gh api "$repo/rulesets" --jq '.[] | [.id, .name, .enforcement]'
gh api "$repo/rules/branches/main"
gh api "$repo/actions/permissions"
```

To reconcile an existing rule, use the ID for the matching name. Review the remote diff first. A PUT replaces that ruleset.

```sh
gh api --method PATCH "$repo" --input .github/repository.json
gh api --method PUT "$repo/rulesets/${MAIN_RULE_ID:?}" --input .github/rulesets/main.json
gh api --method PUT "$repo/rulesets/${TAG_RULE_ID:?}" --input .github/rulesets/release-tags.json
```

Keep full commit SHA pinning enabled under Actions settings and private vulnerability reporting enabled under Security.

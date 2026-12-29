# CI and releases

## Checks before merge

[CI](../.github/workflows/ci.yml) runs on pull requests and pushes to `main` or `epic/**`, `v*` tag pushes and manual runs. **Verify Alnico** installs the locked toolchain and runs `make ci`. This checks module tidiness and integrity, formatting, Go lint, race tests, a build and version smoke test, tool locks, workflow and shell lint, known Go vulnerabilities and committed secrets. It also builds four archives and runs Payout 17 from the extracted Linux amd64 archive against a fresh database. CI uses no provider credentials.

[PR Conventions](../.github/workflows/pr-conventions.yml) checks the title and source branch on open, edit, update, reopen and ready for review. Pass metadata as quoted arguments. Treat titles and branch names as untrusted input.

Both checks have read-only repository access. Pin actions by full commit SHA. Dependabot groups weekly Actions updates and Go minor and patch updates. Keep the [main ruleset](../.github/rulesets/main.json) in sync with job names. When renaming a required check, run both names until the replacement has passed and the live rule has switched.

CI provisions PostgreSQL 16, applies the bootstrap SQL and requires integration tests under the application role. Locally, run `mise exec -- make demo` with Docker or set `ALNICO_TEST_DATABASE_URL` to an isolated, initialized application database and run `ALNICO_REQUIRE_DB=1 mise exec -- make ci`. Tests write data under random test scopes. Without either variable, database tests skip locally. Synthetic HTTP tests use loopback only.

## Rehearse and release

Use `mise exec -- make snapshot` for local archives in `dist/snapshot/`. A manual workflow run uploads the snapshot for seven days. It cannot create a release.

After dependency and license review, tag a reviewed commit on `main` with a stable version such as `v0.1.0`. Check the tag before pushing. The [tag ruleset](../.github/rulesets/release-tags.json) blocks changes and deletion of `v*` tags.

A tag push reruns verification, checks ancestry against `origin/main` and builds Linux and macOS archives for amd64 and arm64. A separate job with `contents: write` downloads the artifacts, verifies SHA-256 checksums and creates a **draft** GitHub release. It does not check out or run project code. Review the notes, extract the archive for your host and verify `./alnico version` against the tag and commit before publishing manually.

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

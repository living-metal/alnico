# Contributing to Alnico

Start with the [brief](BRIEF.md). Use synthetic examples that work without a provider account. Report vulnerabilities [privately](SECURITY.md).

## Branches and pull requests

Branch from current `main`. Use `type/short-slug` or `type/123-short-slug`. Use lowercase letters, numbers, hyphens and dots in the slug. Examples include `fix/12-retain-cursor` and `ci/scaffold-alnico`.

Use [Conventional Commits](https://www.conventionalcommits.org/) for commits and PR titles. Start with `feat`, `fix`, `docs`, `chore`, `refactor`, `test`, `ci`, `perf`, `security`, `build` or `revert`. Add an optional lowercase scope and use `!` for breaking changes. Branches also accept `release/`. Dependabot and Renovate branches may use their own naming schemes.

```sh
./scripts/check-pr.sh 'fix(sync): retain the last safe cursor' fix/12-retain-cursor
```

Link the issue when applicable. Describe the behavior and how you tested it. Keep the branch current with `main`, resolve review threads and wait for **PR Conventions** and **Verify Alnico**. Prefer squash merging so the PR title becomes the commit subject. Rebase merging is also enabled. GitHub deletes merged head branches automatically.

## Local checks

Install Git, Make, [mise](https://mise.jdx.dev/) and a C compiler for the Go race detector. Review the tool configuration before trusting it. From a clean checkout run the following.

```sh
mise trust
make tools
mise exec -- make ci
mise exec -- make snapshot
```

Use `mise exec -- make fmt` to format Go code. Set the Go version in `go.mod` and tool versions in `mise.toml`. Run `make tools-lock` after version changes and review the lockfile diff. The vulnerability scan needs network access. The history scan covers commits, so check staged changes with `mise exec -- gitleaks git --staged --redact` before committing.

## Recovery changes

- Keep provider reads read-only. Preview must leave observations and checkpoints untouched.
- Scope records by tenant, environment, provider and account. Partition checkpoints by resource, query bounds and connector version as well.
- Commit observations and checkpoint advancement together. Test interruption, restart, overlaps and stale writers.
- Keep provider observations distinct from receipts. Preserve unknown intervals. Never synthesize deliveries or ledger postings.
- Use non-negative integer minor units with currency. Never match by amount alone or across currencies.

See [CI and releases](docs/ci-cd.md) for what runs on GitHub.

## Epic branches

For a release epic, branch each task from the latest `epic/vX.Y.Z`. Run the checks and merge completed task branches into the epic. CI runs on pushes and pull requests to `epic/**`. Open one reviewed PR from the epic to `main` with closing references for completed issues. Leave the merge to the maintainer.

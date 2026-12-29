![Alnico — Provider sync and backfill](https://assets.livingmetal.dev/brand/alnico/github/readme-banner.png)

# Alnico

**Find the missing records.** Import provider history, resume from a checkpoint and recover records missing from the local event log.

A refund appears in provider history but has no webhook receipt. Preview the gap, import the observation and keep the API source attached.

> The CLI scaffold is available. Read the [product brief](BRIEF.md) and [implementation plan through v1.0.0](docs/implementation.md).

A [Living Metal](https://livingmetal.dev) project.

## Run the scaffold

Only help and build information are implemented. Sync, preview and storage are planned.

Install [mise](https://mise.jdx.dev/), review `mise.toml` and run the following from the repository root.

```sh
mise trust
make tools
mise exec -- make ci
./bin/alnico version
```

See [Contributing](CONTRIBUTING.md), [CI and releases](docs/ci-cd.md) and the [security policy](SECURITY.md).

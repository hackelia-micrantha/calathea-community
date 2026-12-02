# Agent guidance

Follow the [shared engineering standards](https://github.com/hackelia-micrantha/.github/blob/main/docs/standards/README.md).

## Project-specific requirements

- Follow the kernel ownership boundary in [README.md](README.md) and [docs/architecture/](docs/architecture/). Preserve deterministic local-first evaluation, versioned CLI/schema interfaces, and replay/recovery semantics.
- Keep private product strategy, portfolio data and deployment-specific policy outside the public kernel; do not add a private-repository dependency.

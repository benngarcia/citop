# Security

## Credential handling

- `citop` stores no credentials, API keys, or tokens of its own on disk.
- GitHub Actions reuses `CITOP_GITHUB_TOKEN`, `GH_TOKEN`, `GITHUB_TOKEN`, or the active `gh auth token` session in memory only. Public repositories also work without authentication.
- GitLab CI reuses `CITOP_GITLAB_TOKEN`, `GITLAB_TOKEN`, or `~/.config/glab-cli/config.yml` in memory only. Public projects work without authentication.
- Buildkite reads `CITOP_BUILDKITE_TOKEN` or `BUILDKITE_API_TOKEN`.
- CircleCI reads `CITOP_CIRCLE_TOKEN`, `CIRCLE_TOKEN`, or `~/.circleci/cli.yml`.
- Error strings scrub known token prefixes (`ghp_`, `gho_`, `ghu_`, `ghs_`, `github_pat_`, `glpat-`, `bkua_`, `CCIPAT_`) before rendering to the terminal.

## Local cache

- Completed-run job and step timing metadata is cached at `~/.cache/citop/hydration-v1.json` (directory mode `0700`, file mode `0600`) to avoid redundant API calls.
- Failure log excerpts are stripped before writing to the cache. Pass `--no-cache` to disable disk caching completely.

## Mutating actions

- `citop` is read-only by default.
- Rerun (`r`) and Cancel (`x`) always open a confirmation prompt with **Cancel** focused by default. Pressing `Enter` or `Esc` aborts without sending a write request.

## Reporting issues

Open an issue on `github.com/benngarcia/citop` for non-sensitive bugs, or contact the maintainer directly for security issues.

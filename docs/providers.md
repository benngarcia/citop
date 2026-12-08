# Providers & Authentication

`citop` is platform-agnostic. You can mix targets from different CI providers in a single dashboard:

```sh
citop -r owner/api -r gl:group/web -r bk:org/worker
```

## Target syntax

| Provider | Flag syntax | Auth order | Public repos without auth |
|---|---|---|---|
| GitHub Actions | `-r owner/repo`, `-r gh:owner/repo`, `--all`, `--org <org>` | `CITOP_GITHUB_TOKEN`, `GH_TOKEN`, `GITHUB_TOKEN`, `gh auth token` | Yes (60 req/hr, ETag cached; auth required for private repos & `--all`) |
| GitLab CI | `-r gl:group/project`, `-r gl:https://git.corp/group/proj`, `--all` | `CITOP_GITLAB_TOKEN`, `GITLAB_TOKEN`, `~/.config/glab-cli/config.yml` | Yes (auth required for private repos & `--all`) |
| Buildkite | `-r bk:org/pipeline` | `CITOP_BUILDKITE_TOKEN`, `BUILDKITE_API_TOKEN` | No |
| CircleCI | `-r cci:gh/org/repo` (or `gl/`, `bb/`) | `CITOP_CIRCLE_TOKEN`, `CIRCLE_TOKEN`, `~/.circleci/cli.yml` | No |
| Custom / JSON | `--file runs.json` or `--cmd "script --json"` | None (your command handles auth) | Local |

## Rate-limit behavior

- GET requests send `If-None-Match` with cached `ETag` values. On GitHub Actions, `304 Not Modified` responses cost zero rate-limit quota.
- Completed runs have immutable job and step timelines, so `citop` hydrates each completed run once and caches timing metadata locally in `~/.cache/citop/hydration-v1.json` (pass `--no-cache` to disable).
- Active runs poll every 4 seconds by default (`--poll N`); idle repositories automatically back off to 10 seconds.

## Config file

Optional defaults live in `~/.config/citop/config.toml`:

```toml
targets = ["cli/cli", "gl:gitlab-org/cli"]
poll_seconds = 4
baseline = "ubuntu-latest"
```

# citop

`top` for CI runs. Shows queue wait, setup time, test time, and runner speed on one shared timeline across GitHub Actions, GitLab CI, Buildkite, CircleCI, or JSON streams.

![citop demo](https://raw.githubusercontent.com/benngarcia/citop/main/docs/images/demo.gif)

## Install

```sh
brew install benngarcia/tap/citop
```

```sh
curl -fsSL https://raw.githubusercontent.com/benngarcia/citop/main/install.sh | sh
```

```sh
go install github.com/benngarcia/citop@latest
```

## Run

Inside a git checkout, `citop` reads `git remote get-url origin`. Outside a git repo (when `gh` or `glab` auth is present), bare `citop` opens a global dashboard across all your recently active private and public repos. Public GitHub and GitLab repos work with no token.

```sh
citop                                    # current repo, or global all-repos outside git
citop --all                              # global dashboard across all active repos
citop --org my-org                       # all active repos in a GitHub org
citop -r cli/cli
citop -r gl:gitlab-org/cli
citop -r owner/repo-a -r owner/repo-b
citop --demo
```

Target prefixes: `gh:owner/repo`, `gl:group/project`, `bk:org/pipeline`, `cci:gh/org/repo`. Custom pipelines can pass `--file runs.json` or `--cmd` ([schema](docs/schema.md)).

Bars split wall time into queue wait (`▒`), setup/cache steps (`▓`), and build/test steps (`█`). `┆` marks the workflow `p50` or a baseline pinned with `b`.

Views: `1` timeline, `2` / `Enter` step waterfall (`l` opens failure log), `3` / `c` runner cohort comparison (`g` toggles repo grouping), `4` / `p` history and slowest steps. `a` toggles global all-repos view, `/` filters, `?` shows all keys.

<details>
<summary>Screenshots</summary>

![Timeline](docs/images/timeline.png)
![Waterfall](docs/images/waterfall.png)
![Runners](docs/images/runners.png)

</details>

## Auth & cache

No tokens are stored by `citop`. It reads `GH_TOKEN`/`gh auth token`, `GITLAB_TOKEN`/`glab`, `BUILDKITE_API_TOKEN`, or `CIRCLE_TOKEN` in memory ([providers](docs/providers.md)).

GET polls use `ETag` (`304` uses zero GitHub quota). Completed run timings cache in `~/.cache/citop/hydration-v1.json` (`--no-cache` disables). Rerun (`r`) and cancel (`x`) default focus to Cancel ([SECURITY.md](SECURITY.md)).

[MIT](LICENSE)

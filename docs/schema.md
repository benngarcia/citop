# Open JSON Schema (`--file` / `--cmd`)

Any CI system, benchmark harness, or local build runner can stream data into `citop` via `--file path.json` or `--cmd "your-exporter"`.

Provide either a top-level array of runs or an object `{ "runs": [...] }`:

```json
{
  "runs": [
    {
      "id": "1042",
      "provider": "json",
      "repo": "acme/core",
      "workflow": "CI",
      "number": 1042,
      "branch": "main",
      "commit_sha": "8f4c12a",
      "commit_title": "tighten cache key",
      "status": "passed",
      "created_at": "2026-12-08T12:00:00Z",
      "run_started_at": "2026-12-08T12:00:00Z",
      "finished_at": "2026-12-08T12:00:14Z",
      "jobs": [
        {
          "id": "job-1",
          "name": "test",
          "status": "passed",
          "runner_label": "warm-4vcpu",
          "created_at": "2026-12-08T12:00:00Z",
          "started_at": "2026-12-08T12:00:01Z",
          "finished_at": "2026-12-08T12:00:14Z",
          "steps": [
            {
              "id": "1",
              "name": "actions/checkout@v4",
              "status": "passed",
              "phase": "setup",
              "started_at": "2026-12-08T12:00:01Z",
              "finished_at": "2026-12-08T12:00:02Z"
            },
            {
              "id": "2",
              "name": "go test -race ./...",
              "status": "passed",
              "phase": "work",
              "started_at": "2026-12-08T12:00:02Z",
              "finished_at": "2026-12-08T12:00:14Z"
            }
          ]
        }
      ]
    }
  ]
}
```

Valid `status` values: `queued`, `running`, `passed`, `failed`, `canceled`, `skipped`.
Valid `phase` values: `queue`, `setup`, `work` (if omitted, `citop` classifies steps automatically from `name`).

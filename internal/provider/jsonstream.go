package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

// JSONProvider loads runs from a local JSON file (--file) or external shell
// command (--cmd) using the documented open schema in docs/schema.md.
type JSONProvider struct {
	filePath string
	command  string
	label    string
}

// NewJSONFileProvider reads runs from a JSON file on each poll.
func NewJSONFileProvider(path string) *JSONProvider {
	return &JSONProvider{
		filePath: path,
		label:    "json:" + filepath.Base(path),
	}
}

// NewJSONCommandProvider runs a command that writes JSON runs to stdout.
func NewJSONCommandProvider(cmd string) *JSONProvider {
	short := strings.TrimSpace(cmd)
	if len(short) > 24 {
		short = short[:24] + "..."
	}
	return &JSONProvider{
		command: cmd,
		label:   "cmd:" + short,
	}
}

func (j *JSONProvider) Kind() model.ProviderKind { return model.ProviderJSON }
func (j *JSONProvider) TargetLabel() string      { return j.label }

type jsonEnvelope struct {
	Runs []model.Run `json:"runs"`
}

func (j *JSONProvider) FetchRuns(ctx context.Context, limit int) ([]model.Run, RateInfo, error) {
	var raw []byte
	var err error
	if j.filePath != "" {
		raw, err = os.ReadFile(j.filePath)
		if err != nil {
			return nil, RateInfo{Remaining: -1}, fmt.Errorf("read %s: %w", j.filePath, err)
		}
	} else {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		raw, err = exec.CommandContext(cctx, "sh", "-c", j.command).Output()
		if err != nil {
			return nil, RateInfo{Remaining: -1}, fmt.Errorf("run json command: %w", err)
		}
	}

	var runs []model.Run
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &runs); err != nil {
			return nil, RateInfo{Remaining: -1}, fmt.Errorf("decode json array: %w", err)
		}
	} else {
		var env jsonEnvelope
		if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
			return nil, RateInfo{Remaining: -1}, fmt.Errorf("decode json envelope: %w", err)
		}
		runs = env.Runs
	}

	for i := range runs {
		if runs[i].Provider == "" {
			runs[i].Provider = model.ProviderJSON
		}
		if len(runs[i].Jobs) > 0 {
			runs[i].JobsLoaded = true
			for k := range runs[i].Jobs {
				if len(runs[i].Jobs[k].Steps) > 0 {
					runs[i].Jobs[k].StepsLoaded = true
					for s := range runs[i].Jobs[k].Steps {
						if runs[i].Jobs[k].Steps[s].Phase == "" {
							runs[i].Jobs[k].Steps[s].Phase = model.ClassifyStepPhase(runs[i].Jobs[k].Steps[s].Name, nil)
						}
					}
				}
			}
		}
	}
	if limit > 0 && len(runs) > limit {
		runs = runs[:limit]
	}
	return runs, RateInfo{Remaining: -1}, nil
}

func (j *JSONProvider) HydrateRun(_ context.Context, run model.Run) (model.Run, error) {
	return run, nil
}

func (j *JSONProvider) FetchFailureLog(_ context.Context, _ model.Run, job model.Job) (string, error) {
	if job.FailureSnippet != "" {
		return job.FailureSnippet, nil
	}
	return "(no failure_snippet in JSON payload)", nil
}

func (j *JSONProvider) Rerun(_ context.Context, _ model.Run) error {
	return fmt.Errorf("rerun is read-only for json stream provider")
}

func (j *JSONProvider) Cancel(_ context.Context, _ model.Run) error {
	return fmt.Errorf("cancel is read-only for json stream provider")
}

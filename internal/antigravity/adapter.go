package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

const Provider evidence.Provider = "antigravity"

var source = evidence.SourceIdentity{Kind: "vendor_cli", Name: "agy_quota"}

type Adapter struct{}

func (Adapter) CacheBinding(_ context.Context, _ evidence.Request) (cache.Binding, error) {
	// agy /quota does not identify the account, so the result cannot be safely cached.
	return cache.Binding{}, errors.New("Antigravity quota has no account-bound cache")
}

func (Adapter) Observe(ctx context.Context, request evidence.Request) (evidence.Observation, error) {
	if request.Provider != Provider || request.Profile != "default" || request.All {
		return evidence.Observation{}, evidence.ErrInvalidSelection
	}
	if request.Account != "" {
		return evidence.Observation{}, evidence.ErrWrongAccount
	}

	payload, err := readQuota(ctx)
	if err != nil {
		return evidence.Observation{}, cache.FetchFailure(err)
	}
	result, err := normalize(payload, time.Now().UTC())
	if err != nil {
		return evidence.Observation{}, cache.FetchFailure(err)
	}
	return result, nil
}

func readQuota(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := exec.LookPath("agy")
	if err != nil {
		return nil, errors.New("Antigravity CLI is unavailable on PATH")
	}

	dir, err := os.MkdirTemp("", "remainder-agy-")
	if err != nil {
		return nil, errors.New("could not prepare Antigravity quota command")
	}
	defer os.RemoveAll(dir)
	for _, opener := range []string{"open", "xdg-open", "remainder-no-browser"} {
		if err := os.WriteFile(filepath.Join(dir, opener), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
			return nil, errors.New("could not disable browser prompts for Antigravity quota")
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, path, "-p", "/quota", "--output-format", "json")
	command.Dir = dir
	command.Env = append(os.Environ(),
		"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"BROWSER="+filepath.Join(dir, "remainder-no-browser"),
	)
	command.WaitDelay = time.Second
	var output boundedOutput
	command.Stdout = &output
	if err := command.Run(); err != nil {
		return nil, cache.RequestFailure(ctx, "Antigravity")
	}
	return output.buffer.Bytes(), nil
}

type boundedOutput struct{ buffer bytes.Buffer }

func (b *boundedOutput) Write(p []byte) (int, error) {
	const maxBytes = 1 << 20
	if len(p) > maxBytes-b.buffer.Len() {
		return 0, errors.New("Antigravity quota output is too large")
	}
	return b.buffer.Write(p)
}

type quotaResponse struct {
	Command struct {
		Name string `json:"name"`
		Data struct {
			Groups []struct {
				Buckets []bucket `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

type bucket struct {
	ID        string     `json:"id"`
	Remaining *float64   `json:"remaining_fraction"`
	Reset     *time.Time `json:"reset_time"`
}

func normalize(raw []byte, now time.Time) (evidence.Observation, error) {
	var response quotaResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return evidence.Observation{}, errors.New("Antigravity CLI returned invalid quota JSON")
	}
	if response.Command.Name != "usage" && response.Command.Name != "quota" {
		return evidence.Observation{}, errors.New("Antigravity CLI returned no quota command result")
	}

	buckets := make(map[string]bucket)
	for _, group := range response.Command.Data.Groups {
		for _, quota := range group.Buckets {
			if _, exists := buckets[quota.ID]; exists {
				return evidence.Observation{}, errors.New("Antigravity CLI returned duplicate quota buckets")
			}
			buckets[quota.ID] = quota
		}
	}

	specs := [...]struct {
		bucketID string
		windowID string
		duration time.Duration
	}{
		{"gemini-5h", "gemini_5h", 5 * time.Hour},
		{"gemini-weekly", "gemini_weekly", 7 * 24 * time.Hour},
		{"3p-5h", "claude_gpt_5h", 5 * time.Hour},
		{"3p-weekly", "claude_gpt_weekly", 7 * 24 * time.Hour},
	}
	windows := make([]evidence.Window, 0, len(specs))
	for _, spec := range specs {
		quota := buckets[spec.bucketID]
		if quota.Remaining == nil {
			continue
		}
		fraction := *quota.Remaining
		if fraction < 0 || fraction > 1 {
			return evidence.Observation{}, errors.New("Antigravity quota fraction is outside 0 through 1")
		}
		id := spec.windowID
		percent := fraction * 100
		amount := json.Number(strconv.FormatFloat(percent, 'f', -1, 64))
		state := evidence.ValueDefined
		if percent == 0 {
			state = evidence.ValueZero
		}
		limits := []evidence.Limit{
			{ID: id + "_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: state, Amount: &amount}},
			{ID: id + "_duration", Field: evidence.FieldDuration, Duration: &spec.duration, Value: evidence.Value{State: evidence.ValueUnknown}},
		}
		if quota.Reset != nil && quota.Reset.After(time.Unix(0, 0)) {
			reset := quota.Reset.UTC()
			limits = append(limits, evidence.Limit{ID: id + "_reset", Field: evidence.FieldReset, ResetAt: &reset, Value: evidence.Value{State: evidence.ValueUnknown}})
		}
		windows = append(windows, evidence.Window{ID: evidence.WindowID(id), Scope: evidence.ScopeAccount, Unit: "percent", Limits: limits})
	}
	if len(windows) == 0 {
		return evidence.Observation{}, errors.New("Antigravity CLI returned no recognized quota percentages")
	}
	outcome := evidence.OutcomeComplete
	if len(windows) < len(specs) {
		outcome = evidence.OutcomePartial
	}
	return evidence.Observation{
		SchemaVersion: evidence.SchemaV1, Provider: Provider, Profile: "default",
		Account: evidence.AccountIdentity{Binding: evidence.IdentityUnknown},
		Source:  source, ObservedAt: now, Freshness: evidence.FreshFresh, Outcome: outcome, Windows: windows,
	}, nil
}

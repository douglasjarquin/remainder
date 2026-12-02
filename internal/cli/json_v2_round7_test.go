package cli

import (
	"bytes"
	"encoding/hex"
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

type round7MergeBaseRecord struct {
	SchemaVersion string                `json:"schema_version"`
	BindingHash   string                `json:"binding"`
	Generation    string                `json:"generation,omitempty"`
	Observation   *evidence.Observation `json:"observation,omitempty"`
	LastAttemptAt *time.Time            `json:"last_attempt_at,omitempty"`
	RetryAt       *time.Time            `json:"retry_at,omitempty"`
	LastFailure   cache.FailureKind     `json:"last_failure,omitempty"`
	Revoked       bool                  `json:"revoked,omitzero"`
}

var round7DurationUnmarshalers = json.UnmarshalFunc(func(data []byte, duration *time.Duration) error {
	value, err := strconv.ParseInt(string(data), 10, 64)
	if err != nil {
		return err
	}
	*duration = time.Duration(value)
	return nil
})

func TestExecuteJSONV2_cursorPartialSnapshotUsesStrictMergeBaseV1(t *testing.T) {
	now := fixedCLINow()
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	adapter, requests := round5CursorRateLimitedPlanAdapter(t, now, store)
	liveArgs := []string{"--provider=cursor", "--profile=default", "--allow-keychain-prompt", "--format=json-v2"}
	var liveOut, liveErr bytes.Buffer

	liveCode := executeWithAdapterAt(t.Context(), liveArgs, &liveOut, &liveErr, "test", now, adapter)

	if liveCode != 3 || requests.Load() != 3 {
		t.Fatalf("live code=%d requests=%d stdout=%q stderr=%q", liveCode, requests.Load(), liveOut.String(), liveErr.String())
	}
	binding, err := adapter.cursor.CacheBinding(t.Context(), evidence.Request{Provider: "cursor", Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	snapshotPath := store.SnapshotPath(binding)
	snapshot, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(snapshot, []byte("supplemental_failures")) {
		t.Fatalf("strict v1 snapshot contains supplemental metadata: %s", snapshot)
	}
	var strict round7MergeBaseRecord
	if err := json.Unmarshal(snapshot, &strict, json.RejectUnknownMembers(true), json.WithUnmarshalers(round7DurationUnmarshalers)); err != nil {
		t.Fatalf("merge-base strict v1 decoder rejects snapshot: %v\n%s", err, snapshot)
	}
	generation, generationErr := hex.DecodeString(strict.Generation)
	if strict.Generation == "" || generationErr != nil || len(generation) != 16 || strict.BindingHash != filepath.Base(filepath.Dir(snapshotPath)) || strict.Observation == nil || strict.Observation.Validate() != nil || strict.Observation.Outcome != evidence.OutcomePartial {
		t.Fatalf("strict snapshot=%+v generation_error=%v", strict, generationErr)
	}
	sidecarPath := filepath.Join(filepath.Dir(snapshotPath), "supplemental-failures.json")
	sidecarInfo, err := os.Stat(sidecarPath)
	if err != nil {
		t.Fatalf("supplemental sidecar missing: %v", err)
	}
	if sidecarInfo.Mode().Perm() != 0o600 {
		t.Fatalf("sidecar mode=%v want 0600", sidecarInfo.Mode().Perm())
	}
	sidecar, err := os.ReadFile(sidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"synthetic-cursor-token", "synthetic rate limit", "auth.json", "cli-config.json"} {
		if bytes.Contains(sidecar, []byte(forbidden)) {
			t.Fatalf("sidecar contains forbidden value %q: %s", forbidden, sidecar)
		}
	}

	onlyArgs := []string{"--provider=cursor", "--profile=default", "--cache=only", "--max-age=1m", "--allow-keychain-prompt", "--format=json-v2"}
	var onlyOut, onlyErr bytes.Buffer
	onlyCode := executeWithAdapterAt(t.Context(), onlyArgs, &onlyOut, &onlyErr, "test", now, adapter)
	if onlyCode != 3 || requests.Load() != 3 {
		t.Fatalf("cache-only code=%d requests=%d stdout=%q stderr=%q", onlyCode, requests.Load(), onlyOut.String(), onlyErr.String())
	}
	assertRound5TypedPlanDiagnostic(t, onlyOut.String(), now)

	var cachedOut, cachedErr bytes.Buffer
	cachedCode := executeWithAdapterAt(t.Context(), liveArgs, &cachedOut, &cachedErr, "test", now, adapter)
	if cachedCode != 3 || requests.Load() != 3 {
		t.Fatalf("automatic cached code=%d requests=%d stdout=%q stderr=%q", cachedCode, requests.Load(), cachedOut.String(), cachedErr.String())
	}
	assertRound5TypedPlanDiagnostic(t, cachedOut.String(), now)

	liveV1Args := []string{"--provider=cursor", "--profile=default", "--cache=off", "--allow-keychain-prompt", "--format=json"}
	requests.Store(0)
	var liveV1Out, liveV1Err bytes.Buffer
	liveV1Code := executeWithAdapterAt(t.Context(), liveV1Args, &liveV1Out, &liveV1Err, "test", now, adapter)
	if liveV1Code != 3 || requests.Load() != 3 {
		t.Fatalf("live v1 code=%d requests=%d stdout=%q stderr=%q", liveV1Code, requests.Load(), liveV1Out.String(), liveV1Err.String())
	}
	cachedV1Args := []string{"--provider=cursor", "--profile=default", "--cache=only", "--max-age=1m", "--allow-keychain-prompt", "--format=json"}
	requests.Store(0)
	var cachedV1Out, cachedV1Err bytes.Buffer
	cachedV1Code := executeWithAdapterAt(t.Context(), cachedV1Args, &cachedV1Out, &cachedV1Err, "test", now, adapter)
	if cachedV1Code != 3 || requests.Load() != 0 || cachedV1Out.String() != liveV1Out.String() || cachedV1Err.String() != liveV1Err.String() {
		t.Fatalf("cached v1 code=%d requests=%d stdout=%q stderr=%q live=%q/%q", cachedV1Code, requests.Load(), cachedV1Out.String(), cachedV1Err.String(), liveV1Out.String(), liveV1Err.String())
	}
}

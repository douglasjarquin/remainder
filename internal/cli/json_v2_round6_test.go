package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

func TestExecuteJSONV2_mixedCallerDeadlineDoesNotReportCancellation(t *testing.T) {
	now := fixedCLINow()
	adapter, store, requests := round5CodexLockAdapter(t, now, 0)
	holdRound5CodexRefreshLock(t, adapter, store)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(ctx, []string{"--all", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	if code != 1 || requests.Load() != 0 {
		t.Fatalf("code=%d requests=%d stdout=%q stderr=%q", code, requests.Load(), stdout.String(), stderr.String())
	}
	assertRound5CacheRefreshDiagnostic(t, stdout.String(), "codex")
	envelope := decodeV2Raw(t, stdout.String())
	diagnostics, _ := envelope["diagnostics"].([]any)
	for _, value := range diagnostics {
		diagnostic, _ := value.(map[string]any)
		if diagnostic["category"] == diagnosticCancellation {
			t.Fatalf("caller deadline emitted cancellation diagnostic=%v stdout=%q", diagnostic, stdout.String())
		}
	}
}

func TestExecuteJSONV2_missingProviderReportsCLISelectionAndLegacyParity(t *testing.T) {
	now := fixedCLINow()
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--format=json-v2"}, &stdout, &stderr, "test", now, runtimeAdapter{})
	envelope := decodeV2Raw(t, stdout.String())
	observations, _ := envelope["observations"].([]any)
	diagnostics, _ := envelope["diagnostics"].([]any)
	if code != 1 || len(observations) != 0 || len(diagnostics) != 1 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	diagnostic, _ := diagnostics[0].(map[string]any)
	if diagnostic["category"] != diagnosticInvalidSelection || diagnostic["origin"] != "cli" || diagnostic["scope"] != "selection" {
		t.Fatalf("diagnostic=%v stdout=%q", diagnostic, stdout.String())
	}
	if _, ok := diagnostic["retry_at"]; ok {
		t.Fatalf("invalid_selection carried retry_at: %v", diagnostic)
	}
	if _, ok := diagnostic["provider_retry_at"]; ok {
		t.Fatalf("invalid_selection carried provider_retry_at: %v", diagnostic)
	}

	for _, format := range []string{"compact", "json", "toon"} {
		stdout.Reset()
		stderr.Reset()
		code = executeWithAdapterAt(t.Context(), []string{"--format=" + format}, &stdout, &stderr, "test", now, runtimeAdapter{})
		if code != 1 || stdout.Len() != 0 || stderr.String() != "remainder: quota is unavailable; select a supported provider\n" {
			t.Fatalf("legacy %s code=%d stdout=%q stderr=%q", format, code, stdout.String(), stderr.String())
		}
	}
}

type round6RevokedWriteFailureSource struct {
	binding cache.Binding
	store   *cache.Store
	calls   int
}

func (s *round6RevokedWriteFailureSource) CacheBinding(context.Context, evidence.Request) (cache.Binding, error) {
	return s.binding, nil
}

func (s *round6RevokedWriteFailureSource) Observe(context.Context, evidence.Request) (evidence.Observation, error) {
	s.calls++
	if err := os.Mkdir(s.store.SnapshotPath(s.binding), 0o700); err != nil {
		return evidence.Observation{}, err
	}
	return evidence.Observation{}, &cache.FetchError{Kind: cache.FailureRevoked, Err: errors.New("synthetic revoked credential")}
}

func assertRound6RevocationPersistenceWarning(t *testing.T, output string) {
	t.Helper()
	envelope := decodeV2Raw(t, output)
	diagnostics, _ := envelope["diagnostics"].([]any)
	var warning, revoked bool
	for _, value := range diagnostics {
		diagnostic, _ := value.(map[string]any)
		if diagnostic["category"] == diagnosticCacheWarning {
			warning = true
			if diagnostic["message"] == string(cache.WarningBackoffNotPersisted) {
				t.Fatalf("revoked failure reported lost backoff: %v stdout=%q", diagnostic, output)
			}
			if diagnostic["message"] != "cache failure state was not persisted" {
				t.Fatalf("unexpected warning diagnostic=%v stdout=%q", diagnostic, output)
			}
		}
		if diagnostic["failure_kind"] == string(cache.FailureRevoked) {
			revoked = true
		}
	}
	if !warning || !revoked {
		t.Fatalf("warning=%v revoked=%v diagnostics=%v stdout=%q", warning, revoked, diagnostics, output)
	}
}

func TestExecuteJSONV2_revokedSnapshotWriteFailureReportsFailureStateWarning(t *testing.T) {
	now := fixedCLINow()
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := cache.Binding{Provider: "codex", Profile: "default", ResponseBoundary: "usage", SourceKind: "native_file_http", SourceName: "codex_auth_json", CredentialFingerprint: "synthetic"}
	source := &round6RevokedWriteFailureSource{binding: binding, store: store}
	adapter := runtimeAdapter{codex: source, newStore: func() (*cache.Store, error) { return store, nil }}
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	if code != 1 || source.calls != 1 {
		t.Fatalf("code=%d calls=%d stdout=%q stderr=%q", code, source.calls, stdout.String(), stderr.String())
	}
	assertRound6RevocationPersistenceWarning(t, stdout.String())
}

func TestJSONV2ForwardCompatibilityFixtureDecodesUnknownCategoryAndOptionalFields(t *testing.T) {
	content, err := os.ReadFile("../../docs/remainder/fixtures/json-v2-forward-compat.json")
	if err != nil {
		t.Fatal(err)
	}
	envelope := decodeV2Envelope(t, string(content))
	if len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].Category != "future_provider_hint" {
		t.Fatalf("diagnostics=%+v fixture=%s", envelope.Diagnostics, content)
	}
	var raw map[string]any
	if err := json.Unmarshal(content, &raw); err != nil {
		t.Fatal(err)
	}
	if raw["future_envelope_field"] != "consumer must ignore me" {
		t.Fatalf("missing optional envelope field: %v", raw)
	}
	diagnostics, _ := raw["diagnostics"].([]any)
	diagnostic, _ := diagnostics[0].(map[string]any)
	if diagnostic["future_optional_field"] != "consumer must ignore me too" {
		t.Fatalf("missing optional diagnostic field: %v", diagnostic)
	}
}

func TestExecuteJSONV2_mixedRevokedSnapshotWriteFailureReportsFailureStateWarning(t *testing.T) {
	now := fixedCLINow()
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := cache.Binding{Provider: "codex", Profile: "default", ResponseBoundary: "usage", SourceKind: "native_file_http", SourceName: "codex_auth_json", CredentialFingerprint: "synthetic"}
	source := &round6RevokedWriteFailureSource{binding: binding, store: store}
	adapter := runtimeAdapter{codex: source, newStore: func() (*cache.Store, error) { return store, nil }}
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(t.Context(), []string{"--all", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	if code != 1 || source.calls != 1 || !strings.Contains(stdout.String(), `"failure_kind":"revoked"`) {
		t.Fatalf("code=%d calls=%d stdout=%q stderr=%q", code, source.calls, stdout.String(), stderr.String())
	}
	assertRound6RevocationPersistenceWarning(t, stdout.String())
}

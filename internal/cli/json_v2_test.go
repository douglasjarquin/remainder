package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

type v2EnvelopeFixture struct {
	SchemaVersion string `json:"schema_version"`
	Outcome       string `json:"outcome"`
	Observations  []struct {
		SchemaVersion string `json:"schema_version"`
		Provider      string `json:"provider"`
		Outcome       string `json:"outcome"`
		Windows       []struct {
			Limits []struct {
				State  string      `json:"state"`
				Amount json.Number `json:"amount"`
			} `json:"limits"`
		} `json:"windows"`
	} `json:"observations"`
	Diagnostics []struct {
		Category        string `json:"category"`
		Origin          string `json:"origin"`
		Scope           string `json:"scope"`
		Provider        string `json:"provider"`
		Profile         string `json:"profile"`
		RetryAt         string `json:"retry_at"`
		ProviderRetryAt string `json:"provider_retry_at"`
		Message         string `json:"message"`
	} `json:"diagnostics"`
}

func decodeV2Envelope(t *testing.T, output string) v2EnvelopeFixture {
	t.Helper()
	var envelope v2EnvelopeFixture
	if err := json.Unmarshal([]byte(output), &envelope); err != nil {
		t.Fatalf("decode json-v2: %v\n%s", err, output)
	}
	if envelope.SchemaVersion != "v2" || envelope.Observations == nil || envelope.Diagnostics == nil {
		t.Fatalf("invalid envelope: %s", output)
	}
	return envelope
}

func TestExecuteJSONV2_completeAndCompleteWithZero(t *testing.T) {
	now := fixedCLINow()
	for _, zero := range []bool{false, true} {
		t.Run(fmt.Sprint(zero), func(t *testing.T) {
			observation := providerObservation(now, "codex")
			if zero {
				observation.Windows[0].Limits[0].Value.State = evidence.ValueZero
				zeroAmount := evidence.JSONNumber("0")
				observation.Windows[0].Limits[0].Value.Amount = &zeroAmount
			}
			adapter := &fixtureAdapter{observation: observation}
			var stdout, stderr bytes.Buffer
			code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)
			envelope := decodeV2Envelope(t, stdout.String())
			if code != 0 || stderr.Len() != 0 || adapter.calls != 1 || envelope.Outcome != "complete" || len(envelope.Observations) != 1 || len(envelope.Diagnostics) != 0 {
				t.Fatalf("code=%d calls=%d stdout=%q stderr=%q", code, adapter.calls, stdout.String(), stderr.String())
			}
			if envelope.Observations[0].SchemaVersion != "v1" || envelope.Observations[0].Provider != "codex" {
				t.Fatalf("observation facts changed: %s", stdout.String())
			}
			if zero && (envelope.Observations[0].Windows[0].Limits[0].State != "zero" || envelope.Observations[0].Windows[0].Limits[0].Amount != "0") {
				t.Fatalf("zero fact lost: %s", stdout.String())
			}
		})
	}
}

func TestExecuteJSONV2_partialObservation(t *testing.T) {
	now := fixedCLINow()
	observation := providerObservation(now, "codex")
	observation.Outcome = evidence.OutcomePartial
	observation.Failures = []evidence.Failure{{Scope: "model", Message: "source field unavailable"}}
	adapter := &fixtureAdapter{observation: observation}
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)
	envelope := decodeV2Envelope(t, stdout.String())
	if code != 3 || envelope.Outcome != "partial" || len(envelope.Observations) != 1 || len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].Category != diagnosticQuotaCollectionFailure || envelope.Diagnostics[0].Scope != "model" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

type v2ErrorAdapter struct {
	calls int
	err   error
}

func (a *v2ErrorAdapter) Observe(context.Context, evidence.Request) (evidence.Observation, error) {
	a.calls++
	return evidence.Observation{}, a.err
}

func TestExecuteJSONV2_totalUnavailableTimeoutAndUnknownAreSanitized(t *testing.T) {
	secretErr := errors.New("token synthetic-secret in /private/path")
	for _, test := range []struct {
		name     string
		err      error
		category string
		wantCode int
	}{
		{"unavailable", cache.ErrUnavailable, diagnosticQuotaCollectionFailure, 1},
		{"timeout", context.DeadlineExceeded, diagnosticQuotaCollectionFailure, 1},
		{"unknown", secretErr, diagnosticUnknown, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			adapter := &v2ErrorAdapter{err: test.err}
			var stdout, stderr bytes.Buffer
			code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", fixedCLINow(), adapter)
			envelope := decodeV2Envelope(t, stdout.String())
			if code != test.wantCode || adapter.calls != 1 || envelope.Outcome != "unavailable" || len(envelope.Observations) != 0 || len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].Category != test.category {
				t.Fatalf("code=%d calls=%d stdout=%q stderr=%q", code, adapter.calls, stdout.String(), stderr.String())
			}
			if strings.Contains(stdout.String(), "synthetic-secret") || strings.Contains(stdout.String(), "/private/path") || strings.Contains(stderr.String(), "synthetic-secret") || strings.Contains(stderr.String(), "/private/path") {
				t.Fatalf("secret leaked stdout=%q stderr=%q", stdout.String(), stderr.String())
			}
		})
	}
}

func TestExecuteJSONV2_invalidSelectionAndValueContract(t *testing.T) {
	adapter := runtimeAdapter{}
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--provider=other", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", fixedCLINow(), adapter)
	envelope := decodeV2Envelope(t, stdout.String())
	if code != 2 || envelope.Outcome != "unavailable" || len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].Category != diagnosticInvalidSelection || envelope.Diagnostics[0].Provider != "other" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = executeWithAdapterAt(t.Context(), []string{"value", "--provider=codex", "--profile=default", "--window=weekly", "--field=remaining", "--format=json-v2"}, &stdout, &stderr, "test", fixedCLINow(), &fixtureAdapter{observation: cacheObservation(fixedCLINow())})
	if code != 2 || stdout.Len() != 0 {
		t.Fatalf("value code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

type v2CancelAdapter struct {
	cancel context.CancelFunc
	calls  int
}

func (a *v2CancelAdapter) Observe(ctx context.Context, _ evidence.Request) (evidence.Observation, error) {
	a.calls++
	a.cancel()
	return evidence.Observation{}, ctx.Err()
}

func TestExecuteJSONV2_cancellationAfterFormatSelection(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	adapter := &v2CancelAdapter{cancel: cancel}
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(ctx, []string{"--provider=codex", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", fixedCLINow(), adapter)
	envelope := decodeV2Envelope(t, stdout.String())
	if code != 130 || adapter.calls != 1 || envelope.Outcome != "unavailable" || len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].Category != diagnosticCancellation {
		t.Fatalf("code=%d calls=%d stdout=%q stderr=%q", code, adapter.calls, stdout.String(), stderr.String())
	}
}

func TestExecuteJSONV2_backoffUsesEffectiveStoreDeadlineAndProviderHint(t *testing.T) {
	now := fixedCLINow()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(server.Close)
	adapter := failureRuntimeAdapter(t, server, now)
	args := []string{"--provider=codex", "--profile=default", "--format=json-v2"}
	var stdout, stderr bytes.Buffer
	first := executeWithAdapterAt(t.Context(), args, &stdout, &stderr, "test", now, adapter)
	firstEnvelope := decodeV2Envelope(t, stdout.String())
	stdout.Reset()
	stderr.Reset()
	second := executeWithAdapterAt(t.Context(), args, &stdout, &stderr, "test", now, adapter)
	secondEnvelope := decodeV2Envelope(t, stdout.String())
	want := now.Add(30 * time.Second).Format(time.RFC3339Nano)
	for name, envelope := range map[string]v2EnvelopeFixture{"first": firstEnvelope, "second": secondEnvelope} {
		if len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].RetryAt != want {
			t.Fatalf("%s retry diagnostics=%+v stdout=%q", name, envelope.Diagnostics, stdout.String())
		}
	}
	if first != 1 || second != 1 || firstEnvelope.Diagnostics[0].ProviderRetryAt != want || secondEnvelope.Diagnostics[0].ProviderRetryAt != "" {
		t.Fatalf("codes=%d/%d first=%+v second=%+v", first, second, firstEnvelope.Diagnostics, secondEnvelope.Diagnostics)
	}
}

func TestExecuteJSONV2_retryDeadlineBoundsMissingInvalidAndLargeHints(t *testing.T) {
	now := fixedCLINow()
	for _, test := range []struct {
		name       string
		retryAfter string
		wantHint   string
		wantRetry  time.Time
	}{
		{"missing", "", "", now.Add(time.Second)},
		{"invalid", "not-a-date", "", now.Add(time.Second)},
		{"large", "3600", now.Add(time.Hour).Format(time.RFC3339Nano), now.Add(time.Minute)},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if test.retryAfter != "" {
					w.Header().Set("Retry-After", test.retryAfter)
				}
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			t.Cleanup(server.Close)
			adapter := failureRuntimeAdapter(t, server, now)
			var stdout, stderr bytes.Buffer
			code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)
			envelope := decodeV2Envelope(t, stdout.String())
			if code != 1 || len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].RetryAt != test.wantRetry.Format(time.RFC3339Nano) || envelope.Diagnostics[0].ProviderRetryAt != test.wantHint {
				t.Fatalf("code=%d diagnostics=%+v stdout=%q stderr=%q", code, envelope.Diagnostics, stdout.String(), stderr.String())
			}
		})
	}
}

func TestExecuteJSONV2_wrongAccountAndCacheWarningAreStructuredAndRedacted(t *testing.T) {
	now := fixedCLINow()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"account_id":"acct-test","rate_limit":{"primary_window":{"used_percent":1}}}`))
	}))
	t.Cleanup(server.Close)

	adapter := failureRuntimeAdapter(t, server, now)
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--account=acct-other", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)
	envelope := decodeV2Envelope(t, stdout.String())
	if code != 2 || len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].Category != diagnosticInvalidSelection || envelope.Diagnostics[0].Scope != "account" {
		t.Fatalf("wrong account code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	adapter = failureRuntimeAdapter(t, server, now)
	adapter.newStore = func() (*cache.Store, error) { return nil, errors.New("/private/cache synthetic-secret") }
	stdout.Reset()
	stderr.Reset()
	code = executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)
	envelope = decodeV2Envelope(t, stdout.String())
	if code != 0 || envelope.Outcome != "complete" || len(envelope.Observations) != 1 || len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].Category != diagnosticCacheWarning {
		t.Fatalf("warning code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if strings.Contains(stdout.String(), "synthetic-secret") || strings.Contains(stderr.String(), "synthetic-secret") || strings.Contains(stdout.String(), "/private/cache") || strings.Contains(stderr.String(), "/private/cache") {
		t.Fatalf("secret leaked stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestExecuteJSONV2_mixedPreservesSuccessAndRedactsFailures(t *testing.T) {
	now := fixedCLINow()
	adapter := &mixedFixtureAdapter{results: []collectionResult{
		{Request: evidence.Request{Provider: "codex", Profile: "default"}, Result: cache.Result{Observation: providerObservation(now, "codex")}},
		{Request: evidence.Request{Provider: "claude", Profile: "default"}, Err: errors.New("synthetic-secret /private/path")},
		{Request: evidence.Request{Provider: "grok", Profile: "default"}, Err: context.DeadlineExceeded},
	}}
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--all", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)
	envelope := decodeV2Envelope(t, stdout.String())
	if code != 3 || envelope.Outcome != "partial" || len(envelope.Observations) == 0 || envelope.Observations[0].Provider != "codex" || len(envelope.Diagnostics) < 2 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if strings.Contains(stdout.String(), "synthetic-secret") || strings.Contains(stdout.String(), "/private/path") {
		t.Fatalf("secret leaked: %q", stdout.String())
	}
}

func TestExecuteJSONV2_invalidInvocationDoesNoWork(t *testing.T) {
	adapter := &fixtureAdapter{observation: cacheObservation(fixedCLINow())}
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--format=json-v2", "--unknown"}, &stdout, &stderr, "test", fixedCLINow(), adapter)
	if code != 2 || adapter.calls != 0 || stdout.Len() != 0 {
		t.Fatalf("unknown flag code=%d calls=%d stdout=%q stderr=%q", code, adapter.calls, stdout.String(), stderr.String())
	}

	mixed := &mixedFixtureAdapter{}
	stdout.Reset()
	stderr.Reset()
	code = executeWithAdapterAt(t.Context(), []string{"--format=json-v2", "--all", "--provider=codex"}, &stdout, &stderr, "test", fixedCLINow(), mixed)
	if code != 2 || mixed.calls != 0 || stdout.Len() != 0 {
		t.Fatalf("selector conflict code=%d calls=%d stdout=%q stderr=%q", code, mixed.calls, stdout.String(), stderr.String())
	}
}

func TestExecuteJSONV2_allTotalUnavailableWritesEnvelopeAndScopedStderr(t *testing.T) {
	adapter := &mixedFixtureAdapter{results: []collectionResult{
		{Request: evidence.Request{Provider: "codex", Profile: "default"}, Err: context.DeadlineExceeded},
		{Request: evidence.Request{Provider: "claude", Profile: "default"}, Err: cache.ErrUnavailable},
		{Request: evidence.Request{Provider: "grok", Profile: "default"}, Err: errors.New("synthetic-secret")},
	}, cursorFailure: cache.ErrUnavailable, devinFailure: cache.ErrUnavailable}
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--all", "--format=json-v2"}, &stdout, &stderr, "test", fixedCLINow(), adapter)
	envelope := decodeV2Envelope(t, stdout.String())
	if code != 1 || envelope.Outcome != "unavailable" || len(envelope.Observations) != 0 || len(envelope.Diagnostics) != len(allRequests) {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "codex/default: quota collection timed out") || strings.Contains(stderr.String(), "synthetic-secret") || strings.Contains(stdout.String(), "synthetic-secret") {
		t.Fatalf("stderr/stdout redaction failed stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

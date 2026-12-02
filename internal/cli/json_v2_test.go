package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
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
		FailureKind     string `json:"failure_kind"`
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

type v2CacheFixtureAdapter struct {
	result cache.Result
	err    error
	calls  int
}

func (a *v2CacheFixtureAdapter) Observe(context.Context, evidence.Request) (evidence.Observation, error) {
	a.calls++
	return a.result.Observation, a.err
}

func (a *v2CacheFixtureAdapter) ObserveWithCache(context.Context, evidence.Request, cache.Policy) (cache.Result, error) {
	a.calls++
	return a.result, a.err
}

func publishedFixtureObservation(now time.Time) evidence.Observation {
	amount := evidence.JSONNumber("80")
	return evidence.Observation{
		SchemaVersion: evidence.SchemaV1,
		Provider:      "codex",
		Profile:       "default",
		Account:       evidence.AccountIdentity{LastObserved: "acct-example", Binding: evidence.IdentityVerified},
		Source:        evidence.SourceIdentity{Kind: "native_file_http", Name: "codex_auth_json"},
		ObservedAt:    now,
		Freshness:     evidence.FreshFresh,
		Outcome:       evidence.OutcomeComplete,
		Windows: []evidence.Window{
			{ID: "weekly", Scope: evidence.ScopeAccount, Unit: "percent", Limits: []evidence.Limit{{ID: "weekly_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}}}},
		},
	}
}

type v2FixtureNativeSource struct {
	binding     cache.Binding
	observation evidence.Observation
	calls       int
}

func (s *v2FixtureNativeSource) CacheBinding(context.Context, evidence.Request) (cache.Binding, error) {
	return s.binding, nil
}

func (s *v2FixtureNativeSource) Observe(context.Context, evidence.Request) (evidence.Observation, error) {
	s.calls++
	return s.observation, nil
}

func (s *v2FixtureNativeSource) ObserveWithBinding(ctx context.Context, request evidence.Request) (evidence.Observation, cache.Binding, bool, error) {
	observation, err := s.Observe(ctx, request)
	return observation, s.binding, true, err
}

func v2FixtureBinding() cache.Binding {
	return cache.Binding{Provider: "codex", Profile: "default", ResponseBoundary: "usage", SourceKind: "native_file_http", SourceName: "codex_auth_json", CredentialFingerprint: "synthetic-credential-revision", RevisionEvidence: cache.RevisionEvidenceDistinct}
}

func runRoundTrippedV2Fixture(t *testing.T, now time.Time, observation evidence.Observation) string {
	t.Helper()
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	source := &v2FixtureNativeSource{binding: v2FixtureBinding(), observation: observation}
	adapter := runtimeAdapter{codex: source, newStore: func() (*cache.Store, error) { return store, nil }}
	args := []string{"--provider=codex", "--profile=default", "--format=json-v2"}
	var liveOut, liveErr bytes.Buffer
	liveCode := executeWithAdapterAt(t.Context(), args, &liveOut, &liveErr, "test", now, adapter)
	var cacheOut, cacheErr bytes.Buffer
	cacheArgs := append(append([]string(nil), args...), "--cache=only")
	cacheCode := executeWithAdapterAt(t.Context(), cacheArgs, &cacheOut, &cacheErr, "test", now, adapter)
	if liveCode != 0 || cacheCode != 0 || source.calls != 1 || liveErr.Len() != 0 || cacheErr.Len() != 0 {
		t.Fatalf("live=%d cached=%d calls=%d liveErr=%q cacheErr=%q", liveCode, cacheCode, source.calls, liveErr.String(), cacheErr.String())
	}
	liveEnvelope := decodeV2Raw(t, liveOut.String())
	cacheEnvelope := decodeV2Raw(t, cacheOut.String())
	if !reflect.DeepEqual(liveEnvelope["observation_metadata"], cacheEnvelope["observation_metadata"]) {
		t.Fatalf("live/cache metadata round trip mismatch\nlive: %v\ncache: %v", liveEnvelope["observation_metadata"], cacheEnvelope["observation_metadata"])
	}
	return cacheOut.String()
}

func runLegacyV2Fixture(t *testing.T, now time.Time, observation evidence.Observation) string {
	t.Helper()
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := v2FixtureBinding()
	if _, err := store.Put(t.Context(), binding, observation); err != nil {
		t.Fatal(err)
	}
	source := &v2FixtureNativeSource{binding: binding, observation: evidence.Observation{}}
	adapter := runtimeAdapter{codex: source, newStore: func() (*cache.Store, error) { return store, nil }}
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2", "--cache=only"}, &stdout, &stderr, "test", now, adapter)
	if code != 0 || source.calls != 0 || stderr.Len() != 0 {
		t.Fatalf("code=%d calls=%d stdout=%q stderr=%q", code, source.calls, stdout.String(), stderr.String())
	}
	return stdout.String()
}

func runPublishedFixtureScenario(t *testing.T, name string) string {
	t.Helper()
	now := fixedCLINow()
	var adapter Adapter
	switch name {
	case "json-v2-complete.json":
		adapter = &fixtureAdapter{observation: publishedFixtureObservation(now)}
	case "json-v2-source-context.json":
		observation := publishedFixtureObservation(now)
		amount := evidence.JSONNumber("70")
		observation.Windows = []evidence.Window{{ID: "model_raw_metered_feature_window_3600", Scope: evidence.ScopeModel, Unit: "percent", Limits: []evidence.Limit{{ID: "model_raw_metered_feature_window_3600_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}}}, Metadata: &evidence.WindowMetadata{SourceIdentifiers: []string{"additional_rate_limits[0].rate_limit.primary_window"}, ProviderIdentifier: "raw/metered feature", ProviderIdentifiers: []evidence.ProviderIdentifier{{Field: "metered_feature", Value: "raw/metered feature"}, {Field: "limit_name", Value: "Raw metered feature"}}, Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}}}
		return runRoundTrippedV2Fixture(t, now, observation)
	case "json-v2-legacy-metadata.json":
		return runLegacyV2Fixture(t, now, publishedFixtureObservation(now))
	case "json-v2-partial-cache-warning.json":
		observation := publishedFixtureObservation(now)
		observation.Outcome = evidence.OutcomePartial
		observation.Windows = nil
		observation.Failures = []evidence.Failure{{Scope: "model", Message: "source field unavailable"}}
		adapter = &v2CacheFixtureAdapter{result: cache.Result{Observation: observation, Warning: cache.WarningStorageUnavailable}}
	case "json-v2-unavailable-backoff.json":
		retryAt := now.Add(30 * time.Second)
		adapter = &v2CacheFixtureAdapter{result: cache.Result{FailureKind: cache.FailureTransient, RetryAt: &retryAt}, err: &cache.BackoffError{RetryAt: retryAt}}
	default:
		t.Fatalf("unknown fixture %q", name)
	}
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)
	if stdout.Len() == 0 {
		t.Fatalf("%s code=%d stderr=%q", name, code, stderr.String())
	}
	return stdout.String()
}

func decodePublishedJSON(t *testing.T, content string) any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("decode JSON: %v\n%s", err, content)
	}
	return value
}

func TestExecuteJSONV2_publishedFixturesMatchDeterministicCLIOutput(t *testing.T) {
	for _, name := range []string{"json-v2-complete.json", "json-v2-source-context.json", "json-v2-legacy-metadata.json", "json-v2-partial-cache-warning.json", "json-v2-unavailable-backoff.json"} {
		t.Run(name, func(t *testing.T) {
			content, err := os.ReadFile("../../docs/remainder/fixtures/" + name)
			if err != nil {
				t.Fatal(err)
			}
			actual := runPublishedFixtureScenario(t, name)
			if !reflect.DeepEqual(decodePublishedJSON(t, actual), decodePublishedJSON(t, string(content))) {
				t.Fatalf("fixture mismatch\nactual: %s\nfixture: %s", actual, content)
			}
		})
	}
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
	if code != 2 || envelope.Outcome != "unavailable" || len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].Category != diagnosticInvalidSelection || envelope.Diagnostics[0].Provider != "" {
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

type v2CancelSuccessAdapter struct {
	cancel      context.CancelFunc
	observation evidence.Observation
	calls       int
}

func (a *v2CancelSuccessAdapter) Observe(ctx context.Context, _ evidence.Request) (evidence.Observation, error) {
	a.calls++
	a.cancel()
	return a.observation, nil
}

func (a *v2CancelSuccessAdapter) ObserveWithCache(context.Context, evidence.Request, cache.Policy) (cache.Result, error) {
	panic("cache must be bypassed by --cache=off")
}

func TestExecuteJSONV2_cancellationAfterUsableCollectionTakesPrecedence(t *testing.T) {
	for _, test := range []struct {
		name    string
		outcome evidence.Outcome
	}{
		{"complete", evidence.OutcomeComplete},
		{"partial", evidence.OutcomePartial},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := fixedCLINow()
			observation := providerObservation(now, "codex")
			observation.Outcome = test.outcome
			ctx, cancel := context.WithCancel(t.Context())
			adapter := &v2CancelSuccessAdapter{cancel: cancel, observation: observation}
			var stdout, stderr bytes.Buffer
			code := executeWithAdapterAt(ctx, []string{"--provider=codex", "--profile=default", "--cache=off", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)
			envelope := decodeV2Envelope(t, stdout.String())
			if code != 130 || adapter.calls != 1 || envelope.Outcome != string(test.outcome) || len(envelope.Observations) != 1 || len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].Category != diagnosticCancellation {
				t.Fatalf("code=%d calls=%d stdout=%q stderr=%q", code, adapter.calls, stdout.String(), stderr.String())
			}
		})
	}
}

type cancelingMixedAdapter struct {
	mixedFixtureAdapter
	cancel context.CancelFunc
}

func (a *cancelingMixedAdapter) ObserveAll(ctx context.Context, requests []evidence.Request, policy cache.Policy) []collectionResult {
	a.cancel()
	return a.mixedFixtureAdapter.ObserveAll(ctx, requests, policy)
}

func TestExecuteJSONV2_mixedCancellationTakesPrecedenceOverPartial(t *testing.T) {
	now := fixedCLINow()
	ctx, cancel := context.WithCancel(t.Context())
	adapter := &cancelingMixedAdapter{cancel: cancel, mixedFixtureAdapter: mixedFixtureAdapter{results: []collectionResult{
		{Request: evidence.Request{Provider: "codex", Profile: "default"}, Result: cache.Result{Observation: providerObservation(now, "codex")}},
		{Request: evidence.Request{Provider: "claude", Profile: "default"}, Err: errors.New("private failure")},
		{Request: evidence.Request{Provider: "grok", Profile: "default"}, Result: cache.Result{Observation: providerObservation(now, "grok")}},
	}}}
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(ctx, []string{"--all", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)
	envelope := decodeV2Envelope(t, stdout.String())
	if code != 130 || envelope.Outcome != "partial" || len(envelope.Observations) == 0 || len(envelope.Diagnostics) == 0 || envelope.Diagnostics[len(envelope.Diagnostics)-1].Category != diagnosticCancellation {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestExecuteJSONV2_staleFallbackRepeatsEffectiveRetryDeadlineWithoutRefetch(t *testing.T) {
	now := fixedCLINow()
	var status atomic.Int32
	var requests atomic.Int32
	status.Store(http.StatusOK)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		if status.Load() == http.StatusOK {
			_, _ = w.Write([]byte(`{"account_id":"acct-test","rate_limit":{"primary_window":{"used_percent":1}}}`))
			return
		}
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(int(status.Load()))
	}))
	t.Cleanup(server.Close)
	adapter := failureRuntimeAdapter(t, server, now)
	args := []string{"--provider=codex", "--profile=default", "--refresh", "--stale-on-error", "--format=json-v2"}
	var stdout, stderr bytes.Buffer
	if code := executeWithAdapterAt(t.Context(), args, &stdout, &stderr, "test", now, adapter); code != 0 {
		t.Fatalf("seed code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	status.Store(http.StatusTooManyRequests)
	stdout.Reset()
	stderr.Reset()
	first := executeWithAdapterAt(t.Context(), args, &stdout, &stderr, "test", now, adapter)
	firstEnvelope := decodeV2Envelope(t, stdout.String())
	stdout.Reset()
	stderr.Reset()
	second := executeWithAdapterAt(t.Context(), args, &stdout, &stderr, "test", now, adapter)
	secondEnvelope := decodeV2Envelope(t, stdout.String())
	want := now.Add(30 * time.Second).Format(time.RFC3339Nano)
	if first != 0 || second != 0 || requests.Load() != 2 {
		t.Fatalf("codes=%d/%d requests=%d stdout=%q stderr=%q", first, second, requests.Load(), stdout.String(), stderr.String())
	}
	if len(firstEnvelope.Observations) != 1 || len(secondEnvelope.Observations) != 1 {
		t.Fatalf("stale observations lost first=%q second=%q", firstEnvelope, secondEnvelope)
	}
	if len(firstEnvelope.Diagnostics) == 0 || firstEnvelope.Diagnostics[0].RetryAt != want || firstEnvelope.Diagnostics[0].ProviderRetryAt != want || firstEnvelope.Diagnostics[0].FailureKind != "rate_limited" {
		t.Fatalf("first diagnostics=%+v", firstEnvelope.Diagnostics)
	}
	if len(secondEnvelope.Diagnostics) == 0 || secondEnvelope.Diagnostics[0].RetryAt != want || secondEnvelope.Diagnostics[0].ProviderRetryAt != "" || secondEnvelope.Diagnostics[0].FailureKind != "transient" {
		t.Fatalf("second diagnostics=%+v", secondEnvelope.Diagnostics)
	}
}

func TestExecuteJSONV2_mixedStaleFallbackProjectsCollectionFailureMetadata(t *testing.T) {
	now := fixedCLINow()
	retryAt := now.Add(30 * time.Second)
	fetchErr := &cache.FetchError{Kind: cache.FailureTransient, RetryAt: retryAt, Err: errors.New("rate limited")}
	stale := providerObservation(now, "codex")
	stale.Freshness = evidence.FreshStale
	adapter := &mixedFixtureAdapter{results: []collectionResult{
		{Request: evidence.Request{Provider: "codex", Profile: "default"}, Result: cache.Result{Observation: stale, FromCache: true, CollectionError: fetchErr, FailureKind: cache.FailureTransient, RetryAt: &retryAt, ProviderRetryAt: &retryAt}},
		{Request: evidence.Request{Provider: "claude", Profile: "default"}, Result: cache.Result{Observation: providerObservation(now, "claude")}},
		{Request: evidence.Request{Provider: "grok", Profile: "default"}, Result: cache.Result{Observation: providerObservation(now, "grok")}},
	}}
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--all", "--stale-on-error", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)
	envelope := decodeV2Envelope(t, stdout.String())
	if code != 0 || len(envelope.Observations) != len(allRequests) {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	var found bool
	for _, diagnostic := range envelope.Diagnostics {
		if diagnostic.Provider == "codex" && diagnostic.RetryAt == retryAt.Format(time.RFC3339Nano) && diagnostic.ProviderRetryAt == retryAt.Format(time.RFC3339Nano) && diagnostic.FailureKind == "transient" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing stale retry diagnostics=%+v", envelope.Diagnostics)
	}
}

func TestExecuteJSONV2_cacheOffFailureKindDistinguishesProviderFailures(t *testing.T) {
	now := fixedCLINow()
	for _, test := range []struct {
		name     string
		provider string
		status   int
		want     string
	}{
		{"codex 401", "codex", http.StatusUnauthorized, "revoked"},
		{"codex 500", "codex", http.StatusInternalServerError, "transient"},
		{"codex 429", "codex", http.StatusTooManyRequests, "rate_limited"},
		{"codex 403", "codex", http.StatusForbidden, "revoked"},
		{"claude 403", "claude", http.StatusForbidden, "transient"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(test.status) }))
			t.Cleanup(server.Close)
			adapter := failureRuntimeAdapter(t, server, now)
			var stdout, stderr bytes.Buffer
			code := executeWithAdapterAt(t.Context(), []string{"--provider=" + test.provider, "--profile=default", "--cache=off", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)
			envelope := decodeV2Envelope(t, stdout.String())
			if code != 1 || len(envelope.Diagnostics) != 1 || envelope.Diagnostics[0].FailureKind != test.want {
				t.Fatalf("code=%d diagnostics=%+v stdout=%q stderr=%q", code, envelope.Diagnostics, stdout.String(), stderr.String())
			}
		})
	}
}

func TestExecuteJSONV2_invalidSelectorsNeverEchoRejectedText(t *testing.T) {
	now := fixedCLINow()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"account_id":"acct-test","rate_limit":{"primary_window":{"used_percent":1}}}`))
	}))
	t.Cleanup(server.Close)
	for _, args := range [][]string{
		{"--provider=synthetic-secret", "--profile=default"},
		{"--provider=codex", "--profile=synthetic-secret"},
	} {
		adapter := failureRuntimeAdapter(t, server, now)
		var stdout, stderr bytes.Buffer
		code := executeWithAdapterAt(t.Context(), append(args, "--format=json-v2"), &stdout, &stderr, "test", now, adapter)
		if code != 2 || strings.Contains(stdout.String(), "synthetic-secret") || strings.Contains(stderr.String(), "synthetic-secret") {
			t.Fatalf("args=%q code=%d stdout=%q stderr=%q", args, code, stdout.String(), stderr.String())
		}
	}
}

type failingWriter struct {
	err   error
	calls int
}

func (w *failingWriter) Write([]byte) (int, error) {
	w.calls++
	return 0, w.err
}

func TestExecuteJSONV2_outputWriteErrorIsFixedAndWrittenOnce(t *testing.T) {
	writer := &failingWriter{err: errors.New("synthetic-secret /private/path")}
	var stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2"}, writer, &stderr, "test", fixedCLINow(), &fixtureAdapter{observation: providerObservation(fixedCLINow(), "codex")})
	if code != 2 || writer.calls != 1 || stderr.String() != "remainder: unable to write output\n" || strings.Contains(stderr.String(), "synthetic-secret") {
		t.Fatalf("code=%d calls=%d stderr=%q", code, writer.calls, stderr.String())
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

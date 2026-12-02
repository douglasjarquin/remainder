package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/claude"
	"github.com/douglasjarquin/remainder/internal/cursor"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

func jsonV2SourceBindingStatus(t *testing.T, output string) string {
	t.Helper()
	envelope := decodeV2Raw(t, output)
	metadata, _ := envelope["observation_metadata"].([]any)
	if len(metadata) != 1 {
		t.Fatalf("observation_metadata=%v stdout=%q", envelope["observation_metadata"], output)
	}
	item, _ := metadata[0].(map[string]any)
	binding, _ := item["source_binding"].(map[string]any)
	status, _ := binding["status"].(string)
	if status == "established" {
		t.Fatalf("indistinguishable revision carried established reference: %v", binding)
	}
	return status
}

func runJSONV2Provider(t *testing.T, adapter runtimeAdapter, now time.Time, provider string, extra ...string) (int, string) {
	t.Helper()
	args := []string{"--provider=" + provider, "--profile=default", "--format=json-v2", "--allow-keychain-prompt"}
	args = append(args, extra...)
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), args, &stdout, &stderr, "test", now, adapter)
	if stderr.Len() != 0 && stderr.String() != "remainder: warning: "+string(cache.WarningStorageUnavailable)+"\n" {
		t.Fatalf("stderr=%q stdout=%q", stderr.String(), stdout.String())
	}
	return code, stdout.String()
}

func assertStorageWarningAndUnknownBinding(t *testing.T, output string) {
	t.Helper()
	if jsonV2SourceBindingStatus(t, output) != "unknown" {
		t.Fatalf("stdout=%q", output)
	}
	envelope := decodeV2Raw(t, output)
	diagnostics, _ := envelope["diagnostics"].([]any)
	for _, item := range diagnostics {
		diagnostic, _ := item.(map[string]any)
		if diagnostic["category"] == "cache_warning" && diagnostic["message"] == string(cache.WarningStorageUnavailable) {
			return
		}
	}
	t.Fatalf("missing storage warning diagnostics=%v stdout=%q", diagnostics, output)
}

func TestExecuteJSONV2_ClaudeKeychainStoreInitFailureStaysUnknown(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS Keychain source route")
	}
	now := fixedCLINow()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/profile") {
			fmt.Fprint(w, `{"account":{"uuid":"account-1"}}`)
			return
		}
		fmt.Fprint(w, `{"five_hour":{"utilization":0}}`)
	}))
	t.Cleanup(server.Close)
	adapter := runtimeAdapter{
		claude: claude.New(claude.Options{
			AuthFile:        filepath.Join(t.TempDir(), "missing", ".credentials.json"),
			ProfileEndpoint: server.URL + "/profile",
			UsageEndpoint:   server.URL + "/usage",
			Client:          server.Client(),
			Timeout:         time.Second,
			Now:             func() time.Time { return now },
			KeychainReader: func(context.Context) ([]byte, error) {
				return []byte(`{"claudeAiOauth":{"accessToken":"synthetic-keychain-secret","expiresAt":1788973200000}}`), nil
			},
		}).WithKeychainPrompt(),
		newStore: func() (*cache.Store, error) { return nil, errors.New("synthetic store initialization failure") },
	}
	code, output := runJSONV2Provider(t, adapter, now, "claude")
	if code != 0 {
		t.Fatalf("code=%d stdout=%q", code, output)
	}
	assertStorageWarningAndUnknownBinding(t, output)
}

func TestExecuteJSONV2_CursorKeychainStoreInitFailureStaysUnknown(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS Keychain source route")
	}
	now := fixedCLINow()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch filepath.Base(r.URL.Path) {
		case "GetCurrentPeriodUsage":
			fmt.Fprint(w, `{"billingCycleEnd":"2026-09-15T00:00:00Z","planUsage":{"totalPercentUsed":0}}`)
		case "GetPlanInfo", "GetSandUsageStatus":
			fmt.Fprint(w, `{}`)
		default:
			t.Fatalf("unexpected RPC %q", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	configFile := filepath.Join(t.TempDir(), "cli-config.json")
	if err := os.WriteFile(configFile, []byte(`{"authInfo":{"authId":"user-1","email":"person@example.test"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	adapter := runtimeAdapter{
		cursor: cursor.New(cursor.Options{
			ConfigFile:     configFile,
			KeychainReader: func(context.Context) (string, error) { return "synthetic-cursor-secret", nil },
			Endpoint:       server.URL,
			Client:         server.Client(),
			Timeout:        time.Second,
			Now:            func() time.Time { return now },
		}).WithKeychainPrompt(),
		newStore: func() (*cache.Store, error) { return nil, errors.New("synthetic store initialization failure") },
	}
	code, output := runJSONV2Provider(t, adapter, now, "cursor")
	if code != 0 {
		t.Fatalf("code=%d stdout=%q", code, output)
	}
	assertStorageWarningAndUnknownBinding(t, output)
}

func TestExecuteJSONV2_ClaudeKeychainRotationAndProfileAccountChangeStayUnknown(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS Keychain source route")
	}
	now := fixedCLINow()
	var account atomic.Value
	account.Store("account-1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/profile") {
			fmt.Fprintf(w, `{"account":{"uuid":%q}}`, account.Load().(string))
			return
		}
		fmt.Fprint(w, `{"five_hour":{"utilization":0}}`)
	}))
	t.Cleanup(server.Close)
	token := "first-keychain-secret"
	adapter := runtimeAdapter{
		claude: claude.New(claude.Options{
			AuthFile:        filepath.Join(t.TempDir(), "missing", ".credentials.json"),
			ProfileEndpoint: server.URL + "/profile",
			UsageEndpoint:   server.URL + "/usage",
			Client:          server.Client(),
			Timeout:         time.Second,
			Now:             func() time.Time { return now },
			KeychainReader: func(context.Context) ([]byte, error) {
				return []byte(fmt.Sprintf(`{"claudeAiOauth":{"accessToken":%q,"expiresAt":1788973200000}}`, token)), nil
			},
		}).WithKeychainPrompt(),
	}
	// Use one store root for the whole scenario.
	root := filepath.Join(t.TempDir(), "cache")
	adapter.newStore = func() (*cache.Store, error) {
		return cache.New(root, cache.Options{Now: func() time.Time { return now }}), nil
	}
	code, live := runJSONV2Provider(t, adapter, now, "claude")
	if code != 0 || jsonV2SourceBindingStatus(t, live) != "unknown" {
		t.Fatalf("live code=%d stdout=%q", code, live)
	}
	token = "rotated-keychain-secret"
	account.Store("account-2")
	code, rotated := runJSONV2Provider(t, adapter, now, "claude", "--refresh")
	if code != 0 || jsonV2SourceBindingStatus(t, rotated) != "unknown" {
		t.Fatalf("rotated code=%d stdout=%q", code, rotated)
	}
	code, cached := runJSONV2Provider(t, adapter, now, "claude", "--cache=only")
	if code != 0 || jsonV2SourceBindingStatus(t, cached) != "unknown" {
		t.Fatalf("cached code=%d stdout=%q", code, cached)
	}
}

func TestExecuteJSONV2_CursorKeychainOnlyRotationStaysUnknown(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS Keychain source route")
	}
	now := fixedCLINow()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch filepath.Base(r.URL.Path) {
		case "GetCurrentPeriodUsage":
			fmt.Fprint(w, `{"billingCycleEnd":"2026-09-15T00:00:00Z","planUsage":{"totalPercentUsed":0}}`)
		case "GetPlanInfo", "GetSandUsageStatus":
			fmt.Fprint(w, `{}`)
		default:
			t.Fatalf("unexpected RPC %q", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	configFile := filepath.Join(t.TempDir(), "cli-config.json")
	if err := os.WriteFile(configFile, []byte(`{"authInfo":{"authId":"user-1","email":"person@example.test"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	token := "first-cursor-secret"
	root := filepath.Join(t.TempDir(), "cache")
	adapter := runtimeAdapter{
		cursor: cursor.New(cursor.Options{
			ConfigFile: configFile,
			KeychainReader: func(context.Context) (string, error) {
				return token, nil
			},
			Endpoint: server.URL,
			Client:   server.Client(),
			Timeout:  time.Second,
			Now:      func() time.Time { return now },
		}).WithKeychainPrompt(),
		newStore: func() (*cache.Store, error) {
			return cache.New(root, cache.Options{Now: func() time.Time { return now }}), nil
		},
	}
	binding, err := adapter.cursor.CacheBinding(t.Context(), evidence.Request{Provider: "cursor", Profile: "default"})
	if err != nil || binding.RevisionEvidence != cache.RevisionEvidenceIndistinct {
		t.Fatalf("binding=%+v error=%v", binding, err)
	}
	code, live := runJSONV2Provider(t, adapter, now, "cursor")
	if code != 0 || jsonV2SourceBindingStatus(t, live) != "unknown" {
		t.Fatalf("live code=%d stdout=%q", code, live)
	}
	token = "rotated-cursor-secret"
	code, rotated := runJSONV2Provider(t, adapter, now, "cursor", "--refresh")
	if code != 0 || jsonV2SourceBindingStatus(t, rotated) != "unknown" {
		t.Fatalf("rotated code=%d stdout=%q", code, rotated)
	}
	code, cached := runJSONV2Provider(t, adapter, now, "cursor", "--cache=only")
	if code != 0 || jsonV2SourceBindingStatus(t, cached) != "unknown" {
		t.Fatalf("cached code=%d stdout=%q", code, cached)
	}
}

func TestMetadataForWindowRefusesUnprovenPoolEvidence(t *testing.T) {
	result := metadataForWindow("codex", evidence.Window{Metadata: &evidence.WindowMetadata{Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusEstablished, ID: "arbitrary", JointlyLimits: []evidence.WindowID{"daily"}}}})
	if result.Pool.Status != evidence.PoolStatusUnknown || result.Pool.ID != "" || len(result.Pool.JointlyLimits) != 0 {
		t.Fatalf("pool=%+v", result.Pool)
	}
}

func TestExecuteJSONV2_OverLimitIdentifierDropsOnlyThatValue(t *testing.T) {
	now := fixedCLINow()
	amount := evidence.JSONNumber("70")
	long := strings.Repeat("x", evidence.MaxSerializedMetadataStringBytes+1)
	observation := publishedFixtureObservation(now)
	observation.Windows = []evidence.Window{
		{ID: "first", Scope: evidence.ScopeAccount, Unit: "percent", Limits: []evidence.Limit{{ID: "first_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}}}, Metadata: &evidence.WindowMetadata{ProviderIdentifier: long, ProviderIdentifiers: []evidence.ProviderIdentifier{{Field: "metered_feature", Value: long}, {Field: "limit_name", Value: "short"}}, Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}},
		{ID: "second", Scope: evidence.ScopeAccount, Unit: "percent", Limits: []evidence.Limit{{ID: "second_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}}}, Metadata: &evidence.WindowMetadata{ProviderIdentifier: "valid", Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}},
	}
	output := runRoundTrippedV2Fixture(t, now, observation)
	envelope := decodeV2Raw(t, output)
	metadata, _ := envelope["observation_metadata"].([]any)
	windows, _ := metadata[0].(map[string]any)["windows"].(map[string]any)
	first, _ := windows["first"].(map[string]any)
	second, _ := windows["second"].(map[string]any)
	if _, exists := first["provider_identifier"]; exists {
		t.Fatalf("over-limit provider identifier survived: %v", first)
	}
	identifiers, _ := first["provider_identifiers"].([]any)
	if len(identifiers) != 1 || identifiers[0].(map[string]any)["value"] != "short" || second["provider_identifier"] != "valid" {
		t.Fatalf("first=%v second=%v", first, second)
	}
}

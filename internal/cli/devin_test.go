package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/codex"
	"github.com/douglasjarquin/remainder/internal/devin"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

func TestExecute_native_Devin_supportsCompactJSONAndScalar(t *testing.T) {
	now := fixedCLINow()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeDevinCLIStatus(w)
	}))
	defer server.Close()
	adapter := devinRuntimeAdapter(t, server, now)
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{name: "compact", args: []string{"--provider=devin", "--profile=default", "--cache=off"}, want: `provider="devin" profile="default"`},
		{name: "JSON flattened values", args: []string{"--provider=devin", "--profile=default", "--cache=off", "--format=json"}, want: `"id":"weekly_remaining","field":"remaining","state":"defined","amount":60`},
		{name: "scalar", args: []string{"value", "--provider=devin", "--profile=default", "--window=weekly", "--field=remaining", "--cache=off"}, want: "60\n"},
		{name: "scalar reset", args: []string{"value", "--provider=devin", "--profile=default", "--window=daily", "--field=reset", "--cache=off"}, want: "2026-09-22T08:00:00Z\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := executeWithAdapterAt(t.Context(), test.args, &stdout, &stderr, "test", now, adapter)

			if code != 0 || !strings.Contains(stdout.String(), test.want) || stderr.Len() != 0 {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestExecute_native_Devin_preservesZeroAndUnknownValues(t *testing.T) {
	now := fixedCLINow()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"userStatus":{"userId":"user-test","planStatus":{"dailyQuotaRemainingPercent":0,"dailyQuotaResetAtUnix":"1790064000","weeklyQuotaResetAtUnix":"1790496000"}}}`)
	}))
	defer server.Close()
	adapter := devinRuntimeAdapter(t, server, now)
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(t.Context(), []string{"--provider=devin", "--profile=default", "--cache=off", "--format=json"}, &stdout, &stderr, "test", now, adapter)

	if code != 3 || !strings.Contains(stdout.String(), `"id":"daily_remaining","field":"remaining","state":"zero","amount":0`) || !strings.Contains(stdout.String(), `"id":"weekly_remaining","field":"remaining","state":"unknown"`) || stderr.String() != "remainder: partial evidence\n" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestRuntimeAdapter_Devin_cacheHitPreservesTimestampAndVerifiedIdentity(t *testing.T) {
	now := fixedCLINow()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writeDevinCLIStatus(w)
	}))
	defer server.Close()
	adapter := devinRuntimeAdapter(t, server, now)
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	adapter.newStore = func() (*cache.Store, error) { return store, nil }
	var firstOut, secondOut, stderr bytes.Buffer
	firstCode := executeWithAdapterAt(t.Context(), []string{"--provider=devin", "--profile=default", "--format=json"}, &firstOut, &stderr, "test", now, adapter)
	secondCode := executeWithAdapterAt(t.Context(), []string{"--provider=devin", "--profile=default", "--cache=only", "--max-age=1m", "--format=json"}, &secondOut, &stderr, "test", now, adapter)

	wantTime := `"observed_at":"2026-09-09T16:00:00Z"`
	wantIdentity := `"account":{"last_observed":"user-test","binding":"historical"}`
	if firstCode != 0 || secondCode != 0 || !strings.Contains(firstOut.String(), wantTime) || !strings.Contains(secondOut.String(), wantTime) || !strings.Contains(secondOut.String(), wantIdentity) || requests.Load() != 1 || stderr.Len() != 0 {
		t.Fatalf("codes=%d/%d first=%q second=%q requests=%d stderr=%q", firstCode, secondCode, firstOut.String(), secondOut.String(), requests.Load(), stderr.String())
	}
}

func TestRuntimeAdapter_Devin_accountSelectorFailureIsUsageError(t *testing.T) {
	for _, test := range []struct {
		name     string
		response func(http.ResponseWriter)
		cache    string
	}{
		{name: "mismatched user", response: writeDevinCLIStatus, cache: "--cache=off"},
		{name: "mismatched user through cache", response: writeDevinCLIStatus, cache: "--cache=auto"},
		{name: "response without user id", response: func(w http.ResponseWriter) {
			fmt.Fprint(w, `{"userStatus":{"planStatus":{"dailyQuotaRemainingPercent":80,"dailyQuotaResetAtUnix":"1790064000"}}}`)
		}, cache: "--cache=off"},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := fixedCLINow()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				test.response(w)
			}))
			defer server.Close()
			adapter := devinRuntimeAdapter(t, server, now)
			store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
			adapter.newStore = func() (*cache.Store, error) { return store, nil }
			var stdout, stderr bytes.Buffer

			code := executeWithAdapterAt(t.Context(), []string{"--provider=devin", "--profile=default", "--account=user-other", test.cache}, &stdout, &stderr, "test", now, adapter)

			if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), evidence.ErrWrongAccount.Error()) {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestRuntimeAdapter_Devin_401RevokesAnd429BacksOff(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
	}{
		{name: "401 revokes", status: http.StatusUnauthorized},
		{name: "connect unauthenticated revokes", status: http.StatusBadRequest, body: `{"code":"unauthenticated","message":"bad key"}`},
		{name: "429 backs off", status: http.StatusTooManyRequests},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := fixedCLINow()
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				if test.status == http.StatusTooManyRequests {
					w.Header().Set("Retry-After", "30")
				}
				w.WriteHeader(test.status)
				fmt.Fprint(w, test.body)
			}))
			defer server.Close()
			adapter := devinRuntimeAdapter(t, server, now)
			store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
			adapter.newStore = func() (*cache.Store, error) { return store, nil }
			var stdout, stderr bytes.Buffer
			firstCode := executeWithAdapterAt(t.Context(), []string{"--provider=devin", "--profile=default"}, &stdout, &stderr, "test", now, adapter)
			stdout.Reset()
			stderr.Reset()
			secondArgs := []string{"--provider=devin", "--profile=default", "--cache=only", "--max-age=1m"}
			if test.status == http.StatusTooManyRequests {
				secondArgs = []string{"--provider=devin", "--profile=default"}
			}
			secondCode := executeWithAdapterAt(t.Context(), secondArgs, &stdout, &stderr, "test", now, adapter)

			if firstCode != 1 || secondCode != 1 || stdout.Len() != 0 || stderr.Len() == 0 || requests.Load() != 1 {
				t.Fatalf("codes=%d/%d stdout=%q stderr=%q requests=%d", firstCode, secondCode, stdout.String(), stderr.String(), requests.Load())
			}
		})
	}
}

func TestExecute_native_Devin_missingFileIsOperationalFailure(t *testing.T) {
	adapter := runtimeAdapter{
		codex: codex.Default(),
		devin: devin.New(devin.Options{AuthFile: filepath.Join(t.TempDir(), "missing")}),
		newStore: func() (*cache.Store, error) {
			t.Fatal("cache initialized")
			return nil, nil
		},
	}
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(t.Context(), []string{"--provider=devin", "--profile=default", "--cache=off"}, &stdout, &stderr, "test", fixedCLINow(), adapter)

	if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "credential file is missing") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestExecute_native_Devin_providerSelection(t *testing.T) {
	now := fixedCLINow()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writeDevinCLIStatus(w)
	}))
	defer server.Close()
	adapter := devinRuntimeAdapter(t, server, now)
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(t.Context(), []string{"--provider=devin", "--profile=default", "--format=json", "--cache=off"}, &stdout, &stderr, "test", now, adapter)

	if code != 0 || requests.Load() != 1 || !strings.Contains(stdout.String(), `"provider":"devin"`) || !strings.Contains(stdout.String(), `"source":{"kind":"native_file_http","name":"devin_credentials_toml"}`) {
		t.Fatalf("code=%d requests=%d stdout=%q stderr=%q", code, requests.Load(), stdout.String(), stderr.String())
	}
}

func devinRuntimeAdapter(t *testing.T, server *httptest.Server, now time.Time) runtimeAdapter {
	t.Helper()
	authFile := filepath.Join(t.TempDir(), "credentials.toml")
	if err := os.WriteFile(authFile, []byte(`windsurf_api_key = "synthetic-devin-key"`+"\n"+`api_server_url = "https://server.codeium.com"`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	provider := devin.New(devin.Options{AuthFile: authFile, Endpoint: server.URL, Client: server.Client(), Timeout: time.Second, Now: func() time.Time { return now }})
	return runtimeAdapter{codex: codex.Default(), devin: provider, newStore: func() (*cache.Store, error) {
		return cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }}), nil
	}}
}

func writeDevinCLIStatus(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, `{"userStatus":{"userId":"user-test","email":"user@example.com","teamId":"devin-team$account-test","teamsTier":"TEAMS_TIER_DEVIN_PRO","planStatus":{"planStart":"2026-09-17T13:57:49Z","planEnd":"2026-10-17T13:57:49Z","planInfo":{"planName":"Pro","billingStrategy":"BILLING_STRATEGY_QUOTA","monthlyPromptCredits":-1},"dailyQuotaRemainingPercent":80,"dailyQuotaResetAtUnix":"1790064000","weeklyQuotaRemainingPercent":60,"weeklyQuotaResetAtUnix":"1790496000","availablePromptCredits":-1}},"planInfo":{"planName":"Pro"}}`)
}

func writeDevinCLIUnsupportedNegative(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, `{"userStatus":{"userId":"user-test","planStatus":{"planStart":"2026-09-17T13:57:49Z","planEnd":"2026-10-17T13:57:49Z","planInfo":{"monthlyPromptCredits":-1},"dailyQuotaRemainingPercent":80,"dailyQuotaResetAtUnix":"1790064000","weeklyQuotaRemainingPercent":60,"weeklyQuotaResetAtUnix":"1790496000","availablePromptCredits":-1,"availableFlowCredits":-2,"acuConsumed":"12.5","acuLimit":"-0.5"}}}`)
}

func TestExecute_native_Devin_unsupportedNegativeIsPartialNotUnlimited(t *testing.T) {
	now := fixedCLINow()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeDevinCLIUnsupportedNegative(w)
	}))
	defer server.Close()
	adapter := devinRuntimeAdapter(t, server, now)
	for _, test := range []struct {
		name    string
		args    []string
		want    []string
		reject  []string
		code    int
		wantErr string
	}{
		{
			name:    "JSON",
			args:    []string{"--provider=devin", "--profile=default", "--cache=off", "--format=json"},
			want:    []string{`"outcome":"partial"`, `"id":"acu_remaining","field":"remaining","state":"unknown"`, `"id":"flow_credits_remaining","field":"remaining","state":"unknown"`, `"id":"flow_credits_used","field":"used","state":"unknown"`, `"id":"prompt_credits_remaining","field":"remaining","state":"unlimited"`, `"id":"weekly_remaining","field":"remaining","state":"defined","amount":60`, `"id":"acu_used","field":"used","state":"defined","amount":12.5`},
			reject:  []string{`"id":"acu_remaining","field":"remaining","state":"unlimited"`, `"id":"flow_credits_remaining","field":"remaining","state":"unlimited"`, `"id":"flow_credits_used","field":"used","state":"not_applicable"`},
			code:    3,
			wantErr: "remainder: partial evidence\n",
		},
		{
			name:    "compact",
			args:    []string{"--provider=devin", "--profile=default", "--cache=off"},
			want:    []string{`provider="devin" profile="default"`, "partial", `flow_credits/account:remaining=unknown`, `weekly/account:`, `remaining=60percent`},
			code:    3,
			wantErr: "remainder: partial evidence\n",
		},
		{
			name:    "scalar unsupported field is undefined",
			args:    []string{"value", "--provider=devin", "--profile=default", "--window=flow_credits", "--field=remaining", "--cache=off"},
			code:    2,
			wantErr: "undefined",
		},
		{
			name:    "scalar unsupported ACU field is undefined",
			args:    []string{"value", "--provider=devin", "--profile=default", "--window=acu", "--field=remaining", "--cache=off"},
			code:    2,
			wantErr: "undefined",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := executeWithAdapterAt(t.Context(), test.args, &stdout, &stderr, "test", now, adapter)
			t.Logf("exit=%d\nstdout=%s\nstderr=%s", code, stdout.String(), stderr.String())

			if code != test.code || !strings.Contains(stderr.String(), test.wantErr) {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			if test.code == 2 && stdout.Len() != 0 {
				t.Fatalf("scalar stdout=%q", stdout.String())
			}
			for _, want := range test.want {
				if !strings.Contains(stdout.String(), want) {
					t.Fatalf("missing %s in stdout=%q", want, stdout.String())
				}
			}
			for _, reject := range test.reject {
				if strings.Contains(stdout.String(), reject) {
					t.Fatalf("unexpected %s in stdout=%q", reject, stdout.String())
				}
			}
		})
	}
}

func TestRuntimeAdapter_Devin_oldNormalizationCacheCannotCertifyUnlimited(t *testing.T) {
	now := fixedCLINow()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writeDevinCLIUnsupportedNegative(w)
	}))
	defer server.Close()
	adapter := devinRuntimeAdapter(t, server, now)
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	adapter.newStore = func() (*cache.Store, error) { return store, nil }
	request := evidence.Request{Provider: "devin", Profile: "default"}
	current, err := adapter.devin.CacheBinding(t.Context(), request)
	if err != nil {
		t.Fatalf("CacheBinding: %v", err)
	}
	amount := evidence.JSONNumber("12.5")
	legacyObservation := evidence.Observation{
		SchemaVersion: evidence.SchemaV1, Provider: "devin", Profile: "default",
		Account:    evidence.AccountIdentity{LastObserved: "user-test", Binding: evidence.IdentityVerified},
		Source:     evidence.SourceIdentity{Kind: "native_file_http", Name: "devin_credentials_toml"},
		ObservedAt: now, Freshness: evidence.FreshFresh, Outcome: evidence.OutcomeComplete,
		Windows: []evidence.Window{{ID: "acu", Scope: evidence.ScopeAccount, Unit: "acu", Limits: []evidence.Limit{
			{ID: "acu_used", Field: evidence.Field("used"), Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}},
			{ID: "acu_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueUnlimited}},
		}}},
	}
	legacyPaths := make([]string, 0, 2)
	for _, boundary := range []string{"user_status", "user_status_v2"} {
		legacy := current
		legacy.ResponseBoundary = boundary
		if _, err := store.Put(t.Context(), legacy, legacyObservation); err != nil {
			t.Fatalf("seed legacy cache %s: %v", boundary, err)
		}
		legacyPath := store.SnapshotPath(legacy)
		if legacyPath == store.SnapshotPath(current) {
			t.Fatalf("normalization generation %s does not change the cache key", boundary)
		}
		legacyPaths = append(legacyPaths, legacyPath)
	}

	var onlyOut, onlyErr bytes.Buffer
	onlyCode := executeWithAdapterAt(t.Context(), []string{"value", "--provider=devin", "--profile=default", "--window=acu", "--field=remaining", "--cache=only", "--max-age=1h"}, &onlyOut, &onlyErr, "test", now, adapter)
	t.Logf("cache=only exit=%d stdout=%q stderr=%q", onlyCode, onlyOut.String(), onlyErr.String())
	if onlyCode != 1 || onlyOut.Len() != 0 || onlyErr.String() != "remainder: cached provider evidence is unavailable\n" || requests.Load() != 0 {
		t.Fatalf("cache=only served legacy record: code=%d stdout=%q stderr=%q requests=%d", onlyCode, onlyOut.String(), onlyErr.String(), requests.Load())
	}

	var autoOut, autoErr bytes.Buffer
	autoCode := executeWithAdapterAt(t.Context(), []string{"--provider=devin", "--profile=default", "--cache=auto", "--max-age=1h", "--format=json"}, &autoOut, &autoErr, "test", now, adapter)
	t.Logf("cache=auto exit=%d stdout=%s stderr=%q", autoCode, autoOut.String(), autoErr.String())
	if autoCode != 3 || requests.Load() != 1 || !strings.Contains(autoOut.String(), `"id":"acu_remaining","field":"remaining","state":"unknown"`) || autoErr.String() != "remainder: partial evidence\n" {
		t.Fatalf("cache=auto code=%d stdout=%q stderr=%q requests=%d", autoCode, autoOut.String(), autoErr.String(), requests.Load())
	}
	for _, legacyPath := range legacyPaths {
		if _, err := os.Stat(legacyPath); err != nil {
			t.Fatalf("legacy cache record was removed: %v", err)
		}
	}
}

func writeDevinCLINearSentinelNegative(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, `{"userStatus":{"userId":"user-test","planStatus":{"dailyQuotaRemainingPercent":80,"dailyQuotaResetAtUnix":"1790064000","weeklyQuotaRemainingPercent":60,"weeklyQuotaResetAtUnix":"1790496000","usedFlowCredits":"1","availableFlowCredits":-1.00000000000000001}}}`)
}

func TestExecute_native_Devin_nearSentinelNegativeIsPartialAndUndefined(t *testing.T) {
	now := fixedCLINow()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeDevinCLINearSentinelNegative(w)
	}))
	defer server.Close()
	adapter := devinRuntimeAdapter(t, server, now)
	for _, test := range []struct {
		name    string
		args    []string
		want    []string
		code    int
		wantErr string
	}{
		{
			name:    "JSON",
			args:    []string{"--provider=devin", "--profile=default", "--cache=off", "--format=json"},
			want:    []string{`"outcome":"partial"`, `"id":"flow_credits_remaining","field":"remaining","state":"unknown"`, `"id":"flow_credits_used","field":"used","state":"defined","amount":1`, `"id":"weekly_remaining","field":"remaining","state":"defined","amount":60`},
			code:    3,
			wantErr: "remainder: partial evidence\n",
		},
		{
			name:    "compact",
			args:    []string{"--provider=devin", "--profile=default", "--cache=off"},
			want:    []string{`flow_credits/account:remaining=unknown`, `weekly/account:`, `remaining=60percent`},
			code:    3,
			wantErr: "remainder: partial evidence\n",
		},
		{
			name:    "scalar unsupported field is undefined",
			args:    []string{"value", "--provider=devin", "--profile=default", "--window=flow_credits", "--field=remaining", "--cache=off"},
			code:    2,
			wantErr: "undefined",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := executeWithAdapterAt(t.Context(), test.args, &stdout, &stderr, "test", now, adapter)
			t.Logf("exit=%d\nstdout=%s\nstderr=%s", code, stdout.String(), stderr.String())

			if code != test.code || !strings.Contains(stderr.String(), test.wantErr) {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			if test.code == 2 && stdout.Len() != 0 {
				t.Fatalf("scalar stdout=%q", stdout.String())
			}
			for _, want := range test.want {
				if !strings.Contains(stdout.String(), want) {
					t.Fatalf("missing %s in stdout=%q", want, stdout.String())
				}
			}
		})
	}
}

func writeDevinCLIPercentageStatus(w http.ResponseWriter, percentage string) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"userStatus":{"userId":"user-test","planStatus":{"dailyQuotaRemainingPercent":%s,"dailyQuotaResetAtUnix":"1790064000","weeklyQuotaRemainingPercent":60,"weeklyQuotaResetAtUnix":"1790496000"}}}`, percentage)
}

func TestExecute_native_Devin_percentageUnderflowPreservesWeeklyScalar(t *testing.T) {
	for _, value := range []string{`1e-400`, `"1e-400"`} {
		t.Run(value, func(t *testing.T) {
			now := fixedCLINow()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeDevinCLIPercentageStatus(w, value)
			}))
			defer server.Close()
			adapter := devinRuntimeAdapter(t, server, now)
			for _, test := range []struct {
				name  string
				args  []string
				want  string
				exact bool
			}{
				{name: "JSON report", args: []string{"--provider=devin", "--profile=default", "--cache=off", "--format=json"}, want: `"id":"weekly_remaining","field":"remaining","state":"defined","amount":60`},
				{name: "weekly scalar", args: []string{"value", "--provider=devin", "--profile=default", "--window=weekly", "--field=remaining", "--cache=off"}, want: "60\n", exact: true},
			} {
				t.Run(test.name, func(t *testing.T) {
					var stdout, stderr bytes.Buffer

					code := executeWithAdapterAt(t.Context(), test.args, &stdout, &stderr, "test", now, adapter)

					matched := strings.Contains(stdout.String(), test.want)
					if test.exact {
						matched = stdout.String() == test.want
					}
					if code != 0 || !matched || stderr.Len() != 0 {
						t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
					}
				})
			}
		})
	}
}

func TestExecute_native_Devin_percentageUpperBoundaryUsesExactSourceDecimal(t *testing.T) {
	for _, value := range []string{`100`, `100.0`, `"100"`, `1e2`, `1000e-1`, `99.99999999999999999`, `"99.99999999999999999"`} {
		t.Run(value, func(t *testing.T) {
			now := fixedCLINow()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeDevinCLIPercentageStatus(w, value)
			}))
			defer server.Close()
			adapter := devinRuntimeAdapter(t, server, now)
			var stdout, stderr bytes.Buffer

			code := executeWithAdapterAt(t.Context(), []string{"--provider=devin", "--profile=default", "--cache=off", "--format=json"}, &stdout, &stderr, "test", now, adapter)

			if code != 0 || !strings.Contains(stdout.String(), `"id":"daily_remaining","field":"remaining","state":"defined","amount":100`) || !strings.Contains(stdout.String(), `"id":"weekly_remaining","field":"remaining","state":"defined","amount":60`) || stderr.Len() != 0 {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestExecute_native_Devin_outOfRangePercentageSpellingsFail(t *testing.T) {
	for _, value := range []string{`-1e-400`, `"-1e-400"`, `1e309`, `"1e309"`, `100.00000000000000001`, `"100.00000000000000001"`, `10000000000000000001e-17`} {
		t.Run(value, func(t *testing.T) {
			now := fixedCLINow()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeDevinCLIPercentageStatus(w, value)
			}))
			defer server.Close()
			adapter := devinRuntimeAdapter(t, server, now)
			var stdout, stderr bytes.Buffer

			code := executeWithAdapterAt(t.Context(), []string{"--provider=devin", "--profile=default", "--cache=off", "--format=json"}, &stdout, &stderr, "test", now, adapter)

			if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "Devin quota percent is outside 0 through 100") {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
		})
	}
}

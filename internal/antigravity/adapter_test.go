package antigravity

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/evidence"
)

const quotaJSON = `{"command":{"name":"usage","data":{"groups":[
	{"buckets":[
		{"id":"gemini-weekly","remaining_fraction":0},
		{"id":"gemini-5h","remaining_fraction":0.5,"reset_time":"2026-11-30T07:56:22Z"}
	]},
	{"buckets":[
		{"id":"3p-weekly","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"},
		{"id":"3p-5h","remaining_fraction":0.25}
	]}
]}}}`

func TestObserveUsingVendorQuotaCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX agy fixture")
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	script := "#!/bin/sh\n" +
		"[ \"$#\" = 4 ] && [ \"$1 $2 $3 $4\" = '-p /quota --output-format json' ] || exit 1\n" +
		"open && exit 1\n" +
		"printf '%s' '" + quotaJSON + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	adapter := Adapter{}
	request := evidence.Request{Provider: Provider, Profile: "default"}
	observation, err := adapter.Observe(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if err := observation.Validate(); err != nil {
		t.Fatal(err)
	}
	if observation.Outcome != evidence.OutcomeComplete || len(observation.Windows) != 4 {
		t.Fatalf("unexpected quota observation: %+v", observation)
	}
	want := []string{"50", "0", "25", "100"}
	for i, window := range observation.Windows {
		if got := window.Limits[0].Value.Amount.String(); got != want[i] {
			t.Errorf("%s remaining = %s, want %s", window.ID, got, want[i])
		}
	}
	if observation.Windows[1].Limits[0].Value.State != evidence.ValueZero || len(observation.Windows[3].Limits) != 2 {
		t.Fatal("zero quota must remain zero and epoch reset must remain unknown")
	}
	if _, err := adapter.CacheBinding(t.Context(), request); err == nil {
		t.Fatal("quota without account identity must not be cached")
	}
	request.Account = "different"
	if _, err := adapter.Observe(t.Context(), request); !errors.Is(err, evidence.ErrWrongAccount) {
		t.Fatalf("account selector: %v", err)
	}
}

func TestUnknownQuotaStaysUnavailable(t *testing.T) {
	raw := []byte(`{"command":{"name":"usage","data":{"groups":[{"buckets":[{"id":"gemini-weekly"}]}]}}}`)
	if _, err := normalize(raw, time.Now()); err == nil {
		t.Fatal("missing quota was treated as full")
	}
}

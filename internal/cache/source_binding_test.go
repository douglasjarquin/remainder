package cache

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func TestSourceBindingReferenceIsStableDistinctAndDomainSeparated(t *testing.T) {
	binding := Binding{Provider: "codex", Profile: "default", ResponseBoundary: "usage", SourceKind: "native_file_http", SourceName: "codex_auth_json", CredentialFingerprint: "synthetic-fingerprint", RevisionEvidence: RevisionEvidenceDistinct}
	reference := SourceBindingReference(binding)
	if !strings.HasPrefix(reference, "sbv1_") || len(reference) != len("sbv1_")+64 {
		t.Fatalf("reference=%q", reference)
	}
	if reference != SourceBindingReference(binding) {
		t.Fatal("reference is not deterministic")
	}
	if reference == binding.CredentialFingerprint || strings.TrimPrefix(reference, "sbv1_") == bindingHash(binding) {
		t.Fatalf("reference exposes binding internals: %q", reference)
	}
	raw := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%s", binding.Provider, binding.Profile, binding.ResponseBoundary, binding.SourceKind, binding.SourceName, binding.CredentialFingerprint)
	if strings.TrimPrefix(reference, "sbv1_") == fmt.Sprintf("%x", sha256.Sum256([]byte(raw))) {
		t.Fatal("reference is not domain-separated from the cache-key hash input")
	}

	mutations := []Binding{
		{Provider: "grok", Profile: binding.Profile, ResponseBoundary: binding.ResponseBoundary, SourceKind: binding.SourceKind, SourceName: binding.SourceName, CredentialFingerprint: binding.CredentialFingerprint, RevisionEvidence: RevisionEvidenceDistinct},
		{Provider: binding.Provider, Profile: "other", ResponseBoundary: binding.ResponseBoundary, SourceKind: binding.SourceKind, SourceName: binding.SourceName, CredentialFingerprint: binding.CredentialFingerprint, RevisionEvidence: RevisionEvidenceDistinct},
		{Provider: binding.Provider, Profile: binding.Profile, ResponseBoundary: "other", SourceKind: binding.SourceKind, SourceName: binding.SourceName, CredentialFingerprint: binding.CredentialFingerprint, RevisionEvidence: RevisionEvidenceDistinct},
		{Provider: binding.Provider, Profile: binding.Profile, ResponseBoundary: binding.ResponseBoundary, SourceKind: "other", SourceName: binding.SourceName, CredentialFingerprint: binding.CredentialFingerprint, RevisionEvidence: RevisionEvidenceDistinct},
		{Provider: binding.Provider, Profile: binding.Profile, ResponseBoundary: binding.ResponseBoundary, SourceKind: binding.SourceKind, SourceName: "other", CredentialFingerprint: binding.CredentialFingerprint, RevisionEvidence: RevisionEvidenceDistinct},
		{Provider: binding.Provider, Profile: binding.Profile, ResponseBoundary: binding.ResponseBoundary, SourceKind: binding.SourceKind, SourceName: binding.SourceName, CredentialFingerprint: "other"},
	}
	for index, mutation := range mutations {
		if SourceBindingReference(mutation) == reference {
			t.Fatalf("mutation %d kept reference %q", index, reference)
		}
	}
	if SourceBindingReference(Binding{}) != "" {
		t.Fatal("invalid binding produced a reference")
	}
	indistinct := binding
	indistinct.RevisionEvidence = RevisionEvidenceIndistinct
	if SourceBindingReference(indistinct) != "" {
		t.Fatal("revision-indistinct binding produced a reference")
	}
}

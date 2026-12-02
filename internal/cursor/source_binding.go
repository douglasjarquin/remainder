package cursor

import (
	"context"
	"os"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/evidence"
	"github.com/douglasjarquin/remainder/internal/filestat"
)

func (a Adapter) CacheBinding(ctx context.Context, request evidence.Request) (cache.Binding, error) {
	if err := a.validateRequest(ctx, request); err != nil {
		return cache.Binding{}, err
	}
	if a.goos == "darwin" {
		snapshot, err := readMacConfig(a.configFile)
		if err != nil {
			return cache.Binding{}, cache.FetchFailure(err)
		}
		return cache.Binding{Provider: "cursor", Profile: "default", ResponseBoundary: "usage", SourceKind: keychainSourceIdentity.Kind, SourceName: keychainSourceIdentity.Name, CredentialFingerprint: snapshot.fingerprint, RevisionEvidence: cache.RevisionEvidenceIndistinct}, nil
	}
	info, err := inspectAuthFile(a.authFile)
	if err != nil {
		return cache.Binding{}, cache.FetchFailure(err)
	}
	return fileBinding(a.authFile, info), nil
}

func fileBinding(path string, info os.FileInfo) cache.Binding {
	return cache.Binding{Provider: "cursor", Profile: "default", ResponseBoundary: "usage", SourceKind: fileSourceIdentity.Kind, SourceName: fileSourceIdentity.Name, CredentialFingerprint: filestat.Fingerprint(path, info, ""), RevisionEvidence: cache.RevisionEvidenceDistinct}
}

func fileFingerprint(path string, info os.FileInfo, identity string) string {
	return filestat.Fingerprint(path, info, identity)
}

package serv

import (
	"context"
	"sync"
)

// Subscription polls carry verified identity data, but not the original
// request's closures. Restore the lookup against the current directory.
func (s *graphjinService) restoreLabelResolver(ctx context.Context) context.Context {
	scope := workspaceScope(ctx)
	if scope.label == "" || scope.operatingLabel != nil || s.workspaceDirectory == nil {
		return ctx
	}
	m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	if !ok || scope.membership != m.owner() {
		return ctx
	}
	scope.operatingLabel = sync.OnceValues(func() (labelTarget, error) { return s.workspaceDirectory.operatingLabel(ctx, m, scope.label) })
	return context.WithValue(ctx, workspacePolicyKey{}, scope)
}

// Keep existing keys for accounts without a label. An unavailable label
// must never resolve an existing book, publication or linked calculation.
func labelStorageKey(ctx context.Context, key string) string {
	t, err := activeLabel(ctx)
	if err != nil {
		return workspaceKey("unavailable", taskRandomHex())
	}
	return storageKeyForLabel(t.key, key)
}

func storageKeyForLabel(label, key string) string {
	if label == "" {
		return key
	}
	return workspaceKey(label, key)
}

func scopedArtifactID(ctx context.Context, owner, kind, name string) string {
	return artifactID(labelStorageKey(ctx, owner), kind, name)
}

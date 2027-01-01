package serv

import (
	"context"
	"sync"
)

// Resolve lazily using the context at the point of use. A send can
// already own the installation's only connection by then.
func (d *workspaceDirectory) labelResolver(member workspaceMembership, label string) func(context.Context) (labelTarget, error) {
	var once sync.Once
	var target labelTarget
	var err error
	return func(ctx context.Context) (labelTarget, error) {
		once.Do(func() { target, err = d.operatingLabel(ctx, member, label) })
		return target, err
	}
}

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
	scope.operatingLabel = s.workspaceDirectory.labelResolver(m, scope.label)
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

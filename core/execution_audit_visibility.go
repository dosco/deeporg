package core

import "context"

// AuditVisibility resolves the current discovery role once per inspection.
// The returned predicate is request-scoped. Suppress a whole fragment if a
// source, table, or column is hidden, including its aliases and result paths.
// Callers must also check ownership and any service-specific system policy.
func (g *GraphJin) AuditVisibility(ctx context.Context) func(AuditFragment) bool {
	gj, err := g.getEngine()
	if err != nil {
		return func(AuditFragment) bool { return false }
	}
	v := gj.metadataVisibility(ctx)
	return func(f AuditFragment) bool {
		if !v.allowed || f.Source == "" || len(f.Uses) == 0 {
			return false
		}
		database := f.Source
		switch f.Kind {
		case "remote":
			database = f.Mount
			if database == "" || !SourceAccessAllowed(ctx, f.Source, false) {
				return false
			}
		case "database", "nanodb", "managed":
		default:
			return false
		}
		db := gj.databases[database]
		if db == nil || db.schema == nil {
			return false
		}
		for _, u := range f.Uses {
			t, err := db.schema.Find(u.Schema, u.Table)
			// Find can resolve aliases and fall back to a single match across
			// schemas. Neither is evidence that the original binding still exists.
			if err != nil || t.Name != u.Table || t.Schema != u.Schema || !v.table(database, t) {
				return false
			}
			if f.Kind == "remote" {
				switch t.Type {
				case "remote":
					source, _ := gj.remoteRequestSource(t.Name + t.PrimaryCol.FKeyTable)
					if source != f.Source {
						return false
					}
				case "openapi_mutation":
					if gj.openapiRuntime == nil {
						return false
					}
					op, _, ok := gj.openapiRuntime.MutationByRoot(t.Name)
					if !ok || op.SourceName != f.Source || !gj.conf.authorizeOpenAPIOperation(ctx, op, v.role).Allowed {
						return false
					}
				default:
					return false
				}
			} else if t.Type == "remote" || t.Type == "openapi_mutation" || (t.Database != "" && t.Database != database) {
				return false
			}
			for _, col := range u.Columns {
				c, err := t.GetColumn(col.Name)
				if err != nil || c.Name != col.Name || !v.column(database, t, c) {
					return false
				}
			}
		}
		return true
	}
}

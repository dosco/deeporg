package serv

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const (
	revisionSignalRootTable  = "gj_internal_revision"
	internalRecoveryInterval = time.Hour
)

type revisionSignalHandler struct {
	service *graphjinService
}

type revisionSignal struct {
	Domain   string
	Revision int64
}

func (h revisionSignalHandler) ManagedQueryTables() []core.ManagedTable {
	if h.service == nil || h.service.conf() == nil || !h.service.conf().Artifacts.Enabled {
		return nil
	}
	return []core.ManagedTable{managedTable(revisionSignalRootTable, []core.ManagedColumn{
		cpCol("domain", "text", true),
		cpCol("revision", "integer", false),
		cpCol("updated_at", "text", false),
	})}
}

func (h revisionSignalHandler) ExecuteManagedQuery(
	ctx context.Context,
	req core.ManagedQueryRequest,
) (json.RawMessage, error) {
	if h.service == nil {
		return nil, fmt.Errorf("revision signal service is unavailable")
	}
	role, _ := ctx.Value(core.UserRoleKey).(string)
	if role != graphjinInternalStoreRole {
		return nil, fmt.Errorf("revision signal access denied")
	}
	out := make(map[string]any, len(req.Roots))
	for _, root := range req.Roots {
		if root.Table != revisionSignalRootTable {
			return nil, fmt.Errorf("unsupported GraphJin revision signal root: %s", root.Table)
		}
		rows, err := h.service.internalStoreAllRowsOrdered(ctx, h.service.storeQuery("revisions", revisionStoreFields).Where(gql.In("domain", []string{"artifacts", "watches", "watch_events", "tasks", "notifications"})), "domain")
		if err != nil {
			return nil, err
		}
		rows = h.revisionRows(rows)
		out[root.FieldName] = filterRows(applyManagedQuery(rows, root), root.Fields)
	}
	return json.Marshal(out)
}

func (h revisionSignalHandler) revisionRows(stored []map[string]any) []map[string]any {
	domains := []string{"artifacts"}
	if h.service != nil && h.service.watchesEnabled() {
		domains = append(domains, "watches", "watch_events")
	}
	if h.service != nil && h.service.tasksEnabled() {
		domains = append(domains, "tasks")
	}
	if h.service != nil && h.service.notificationsEnabled() {
		domains = append(domains, "notifications")
	}
	byDomain := make(map[string]map[string]any, len(stored))
	for _, row := range stored {
		domain := strings.TrimSpace(stringMapValue(row, "domain"))
		if domain != "" {
			byDomain[domain] = row
		}
	}
	rows := make([]map[string]any, 0, len(domains)+len(stored))
	for _, domain := range domains {
		if row := byDomain[domain]; row != nil {
			rows = append(rows, row)
			delete(byDomain, domain)
			continue
		}
		rows = append(rows, map[string]any{
			"domain":     domain,
			"revision":   int64(0),
			"updated_at": "",
		})
	}
	for _, row := range stored {
		domain := strings.TrimSpace(stringMapValue(row, "domain"))
		if byDomain[domain] != nil {
			rows = append(rows, row)
			delete(byDomain, domain)
		}
	}
	return rows
}

func (s *graphjinService) revisionSignals(ctx context.Context, domain string, emitInitial bool) <-chan revisionSignal {
	out := make(chan revisionSignal, 1)
	domain = strings.TrimSpace(domain)
	if s == nil || domain == "" || s.gj() == nil {
		close(out)
		return out
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s = s.liveService()
	l := s.listenRevisions(map[string]string{domain: domain})
	go func() {
		defer close(out)
		defer s.revisions.remove(l)
		var last int64
		initialized := false
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-l.ready:
				if !ok {
					return
				}
				if v, ok := s.revisions.drain(l)[domain]; ok {
					initialized = publishRevisionSignal(out, revisionSignal{Domain: domain, Revision: v}, emitInitial, initialized, &last)
				}
			}
		}
	}()
	return out
}

func publishRevisionSignal(
	out chan revisionSignal,
	signal revisionSignal,
	emitInitial bool,
	initialized bool,
	lastRevision *int64,
) bool {
	if lastRevision == nil {
		return initialized
	}
	if !initialized {
		*lastRevision = signal.Revision
		if emitInitial {
			select {
			case out <- signal:
			default:
			}
		}
		return true
	}
	if signal.Revision == *lastRevision {
		return true
	}
	*lastRevision = signal.Revision
	// Replace a queued signal with the latest durable watermark.
	select {
	case <-out:
	default:
	}
	select {
	case out <- signal:
	default:
	}
	return true
}

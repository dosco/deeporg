package serv

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

type documentPage struct {
	Source string `json:"source"`
	Cursor string `json:"cursor"`
}
type documentPageResult struct {
	Result documentResult `json:"result"`
	Cursor string         `json:"cursor,omitempty"`
}

func documentPageSize(d gjagent.WorkDocument, source string) int {
	for _, b := range d.Blocks {
		if b.Source == source && b.PageSize > 0 {
			return b.PageSize
		}
	}
	return 0
}

func (s *graphjinService) nextDocumentPage(ctx context.Context, ns string, v documentView, c documentCommand) (documentPageResult, error) {
	var empty documentPageResult
	if c.Revision != v.Head || c.Capture != "" {
		return empty, errDocumentConflict
	}
	p := c.Page
	if p == nil || p.Cursor == "" || len(p.Cursor) > 8192 || documentPageSize(v.Document, p.Source) == 0 {
		return empty, errDocumentRead
	}
	// Retain the controls and the full revision's authorization check. Only
	// the requested definition is read and no page is written to the cache.
	d := v.Document
	for _, q := range d.Definitions {
		if q.ID == p.Source {
			d.Definitions = []gjagent.DocumentDefinition{q}
			page, err := s.executeDocument(ctx, ns, d, c, v.Access.Grant)
			if err != nil {
				return empty, err
			}
			result := page.Snapshot.Results[p.Source]
			if v.Access.Limited {
				result = sectionResult(d, p.Source, result)
			}
			return documentPageResult{result, page.Cursors[p.Source]}, nil
		}
	}
	return empty, errDocumentRead
}

// One connection multiplexes native subscriptions for the visible revision.
// Send only invalidations. The next live read verifies all evidence again,
// recalculates dependent cells and resets cursors together.
func (s *graphjinService) streamDocument(ctx context.Context, ns string, w http.ResponseWriter, c documentCommand) error {
	flusher, ok := w.(http.Flusher)
	if !ok || c.ID == "" || c.Revision <= 0 || c.Submission != nil || c.Capture != "" || c.Page != nil || c.Patch != nil || len(c.Definitions) > 0 {
		return errDocumentRead
	}
	v, err := s.loadDocument(ctx, ns, c.DocumentRef)
	if err != nil {
		return err
	}
	if v.Access.Role == docReport || c.Sharing != nil {
		return errDocumentAccess
	}
	if v.Head != c.Revision {
		return errDocumentConflict
	}
	d := v.Document
	inputs, err := d.Inputs(c.Inputs)
	if err != nil {
		return err
	}
	period := c.Period
	if period == nil {
		period = d.Period
	}
	if period != nil && (d.Period == nil || !period.Valid()) {
		return errDocumentRead
	}
	sources := map[string]bool{}
	for _, b := range d.Blocks {
		if b.Subscribe {
			sources[b.Source] = true
		}
	}
	if len(sources) == 0 {
		return errors.New("no subscriptions enabled")
	}
	rt := s.runtime()
	ctx, cancel := context.WithCancel(ctx)
	members := []*core.Member{}
	defer func() {
		cancel()
		for _, m := range members {
			m.Unsubscribe()
		}
	}()
	type reportChange struct {
		member *core.Member
		result *core.Result
	}
	changed := make(chan reportChange, 1)
	for _, q := range d.Definitions {
		if !sources[q.ID] {
			continue
		}
		_, bindings, err := q.Inspect()
		if err != nil {
			return err
		}
		vars, err := bindings.Resolve(period, inputs)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(vars)
		if err != nil {
			return err
		}
		rc := &core.RequestConfig{}
		if ns != "" {
			rc.SetNamespace(ns)
		}
		m, err := s.gj().SubscribeReport(ctx, q.Query, documentPageSize(d, q.ID), raw, rc)
		if err != nil {
			return errDocumentRead
		}
		members = append(members, m)
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case result, open := <-m.Result:
					if !open || result == nil || len(result.Errors) > 0 || !m.SourceAccessCurrent(ctx) {
						cancel()
						return
					}
					select {
					case changed <- reportChange{m, result}:
					default:
					}
				}
			}
		}()
	}
	if len(members) != len(sources) {
		return errDocumentRead
	}
	startSSE(w)
	flusher.Flush()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		var message string
		var change reportChange
		select {
		case <-ctx.Done():
			writeSSEComplete(w, flusher)
			return nil
		case <-ping.C:
			message = ": ping\n\n"
		case change = <-changed:
			message = "event: change\ndata: {}\n\n"
		}
		if s.runtime() != rt || !core.SourceAccessStillCurrent(ctx) || !s.documentAllowed(ctx, systemActionRead) {
			writeSSEComplete(w, flusher)
			return nil
		}
		if v.Access.Role != docOwner {
			fresh, err := s.loadDocument(ctx, ns, c.DocumentRef)
			if err != nil || fresh.Access.Grant != v.Access.Grant || fresh.Head != v.Head {
				writeSSEComplete(w, flusher)
				return nil
			}
		}
		for _, m := range members {
			if !m.SourceAccessCurrent(ctx) {
				writeSSEComplete(w, flusher)
				return nil
			}
		}
		if _, err = io.WriteString(w, message); err != nil {
			return nil
		}
		flusher.Flush()
		if change.member != nil {
			change.member.ObserveDelivery(withUsagePath(ctx, "document"), change.result)
		}
	}
}

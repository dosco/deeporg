package serv

import (
	"context"
	"database/sql"
	"slices"

	"github.com/dosco/graphjin/core/v4"
)

// A link is consent for one exact audience. Keep it with the existing
// monitor so stop, unlink and a worker's commit use the same revision.
type reportDestination struct {
	Room    string `json:"room"`
	Version string `json:"version"`
}

type reportRoom struct {
	reportDestination
	Title  string `json:"title"`
	Linked bool   `json:"linked"`
}

func (s *graphjinService) reportRooms(ctx context.Context, mon standingMonitor, profile string) []reportRoom {
	if !s.conversationAllowed(ctx) || s.gj().SharedReadCheck(ctx, false)(nil) != nil {
		return nil
	}
	heads, err := s.conversationHeads(ctx, "")
	if err != nil {
		return nil
	}
	var result []reportRoom
	for _, v := range heads {
		d := reportDestination{v.ID, v.Version}
		linked := slices.Contains(mon.Destinations, d)
		if linked || v.activeBot(participantBotID(ctx, profile)) {
			result = append(result, reportRoom{d, v.Title, linked})
		}
	}
	return result
}

func (s *graphjinService) changeReportRoom(ctx context.Context, w standingWorkflow, cmd blueprintCommand, m standingMonitor, rev int64) (standingView, error) {
	var empty standingView
	if cmd.Destination == nil {
		return empty, errRevenueChanged
	}
	d := *cmd.Destination
	if !m.Active || w.ReportTask == "" || m.Report == nil || cmd.Expected != m.view(rev, nil).Revision || d.Room == "" || d.Version == "" {
		return empty, errRevenueChanged
	}
	index := slices.Index(m.Destinations, d)
	if cmd.Action == "unlink" {
		if index < 0 {
			return empty, errRevenueChanged
		}
		m.Destinations = slices.Delete(m.Destinations, index, index+1)
	} else {
		in, err := s.standingInput(ctx, w, m, false)
		if err != nil || m.Pin != in.pin || index >= 0 {
			return empty, errRevenueChanged
		}
		if _, _, _, ok := s.reportAudience(ctx, d, in); !ok {
			return empty, errReportAudience
		}
		m.Destinations = slices.DeleteFunc(m.Destinations, func(old reportDestination) bool { return old.Room == d.Room })
		if len(m.Destinations) >= conversationMaxPeople {
			return empty, errRevenueChanged
		}
		m.Destinations = append(m.Destinations, d)
	}
	if err := saveStandingMonitor(ctx, s.blueprintStore(), w, m, rev); err != nil {
		return empty, err
	}
	return m.view(rev+1, nil), nil
}

// A metric name and its count require access to the same published
// definition as well as the underlying data. Recheck both on every read.
func (s *graphjinService) canReadReportMetric(ctx context.Context, publication string) bool {
	if publication == "" {
		return true
	}
	pubs, err := s.blueprintPublications(ctx, "")
	return err == nil && slices.ContainsFunc(pubs, func(p workPublication) bool { return blueprintPublicationID(p) == publication })
}

func (s *graphjinService) reportAudience(ctx context.Context, d reportDestination, in standingInput) (conversationView, conversationJob, conversationReaders, bool) {
	var j conversationJob
	var readers conversationReaders
	v, err := s.conversationFor(ctx, d.Room)
	bot := participantBotID(ctx, in.mapping.Profile)
	if err != nil || v.Version != d.Version || !v.activeBot(bot) || in.mapping.Before != "" {
		return v, j, readers, false
	}
	members, err := s.conversationMembers(ctx, v)
	if err != nil || len(members) == 0 {
		return v, j, readers, false
	}
	_, stamp := s.conversationProfile(ctx, bot, v.Me)
	j.owner, j.Bot, j.input.BotStamp = v.Me, bot, stamp
	readers, ok := s.conversationReaders(ctx, v, members, j)
	if !ok {
		return v, j, readers, false
	}
	for _, viewer := range readers.contexts {
		if s.gj().SharedReadCheck(viewer, false)(nil) != nil || !s.canReadReportMetric(viewer, in.mapping.Publication) {
			return v, j, readers, false
		}
	}
	return v, j, readers, true
}

// Reuse the monitor's audited calculation. Save its checkpoint and any
// eligible posts in one store transaction. A changed audience loses only
// its own link. A failed write rolls back the entire check.
func (s *graphjinService) saveCountAndPosts(ctx context.Context, w standingWorkflow, m standingMonitor, rev int64, in standingInput, audit *runAuditRecorder) error {
	var req shareRequirements
	verified := req.fold(audit.snapshot(), s.conf().storeVersion, nil) == nil && len(req.fragments) > 0
	var delivered []reportDestination
	err := s.conversationTransaction(ctx, func(c context.Context, tx *sql.Tx) error {
		delivered = nil
		for _, d := range m.Destinations {
			v, j, readers, ok := s.reportAudience(c, d, in)
			if !verified || !ok {
				continue
			}
			proof := conversationProof{Config: s.conf().storeVersion, BotStamp: j.input.BotStamp, Label: readers.labels[v.Me], Labels: readers.labels, Reads: req.fragments, Publication: in.mapping.Publication}
			if !s.conversationProofAllowed(c, j, readers, proof, true) {
				continue
			}
			msg := conversationMessage{ID: documentHash(w.ReportTask, d, rev), Seq: v.Head + 1, AuthorID: v.Me, BotID: j.Bot,
				Content: in.publication.Rule.Name + " · " + m.LastCount, evidence: jsonText(proof)}
			if err := s.moveConversation(c, tx, v, msg.Seq, v.Version); err != nil {
				return err
			}
			if err := s.insertConversationPost(c, v, msg, ""); err != nil {
				return err
			}
			delivered = append(delivered, d)
		}
		next := m
		next.Destinations = delivered
		local := *s.blueprintStore()
		local.tx = tx
		return saveStandingMonitor(c, &local, w, next, rev)
	})
	if err != nil {
		return err
	}
	for _, d := range delivered {
		s.signalConversationRoom(s.conversationScope(ctx), d.Room)
	}
	if len(delivered) != len(m.Destinations) {
		s.standingNotice(ctx, w, "destinations-"+documentHash(m.Destinations), "A scheduled count could not be shared. Review the conversation and link it again in Blueprints → Running.")
	}
	return nil
}

func (s *graphjinService) countAudit(ctx context.Context, m standingMonitor) (context.Context, *runAuditRecorder) {
	if len(m.Destinations) == 0 {
		return ctx, nil
	}
	a := newRunAudit(ctx, s.conf().storeVersion, auditInputs{ReviewedInputs: true})
	return core.WithExecutionAudit(ctx, a.record), a
}

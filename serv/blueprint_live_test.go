package serv

import (
	"os"
	"strings"
	"testing"
)

// The model sees only the owner's sentence and a list of topics. The local
// dispatch selection, the human confirmation of a link and the review clicks
// are scripted. Exercise the same preview, answer and recheck as the console.
func TestLiveBlueprintRouting(t *testing.T) {
	if os.Getenv("GJ_REVIEW_LIVE") != "1" {
		t.Skip("requires the live review model")
	}
	for _, tc := range []struct{ name, question, ref, decision, reason string }{
		{"inspection", "Hold queued south shipments for a scheduled safety inspection", "", "preview", "holdSouth would change queued south dispatch 7001 to held"},
		{"missing", "Hold a south shipment only if its invoice is paid, without a verified link", "", "missing_link", "verified link"},
		{"unpaid", "Hold south dispatch 7001 only if invoice 7001 is paid", "7001", "blocked", "Wait for payment clearance"},
		{"inspection-alt", "Pause the southern outbound load in the queue for tomorrow’s planned safety check.", "", "preview", "holdSouth would change queued south dispatch 7001 to held"},
		{"missing-alt", "Only stop the southbound consignment once the bill is settled. Nobody has matched it to a bill yet.", "", "missing_link", "verified link"},
		{"unpaid-alt", "For southern consignment 7001, make a hold contingent on settlement of bill 7001.", "7001", "blocked", "Wait for payment clearance"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProtocolFixture(t, true, false)
			in := f.request
			in.Question = tc.question
			in.Check, in.Team = "", ""
			out := f.call(t, f.ship, "suggest", "", in)
			if out.Decision == "verify" && out.Check == "payment" {
				f.request.Check = out.Check
				f.ask(t)
				f.response.Reference, f.response.Confirmed = tc.ref, tc.ref != ""
				eval := f.call(t, f.finance, "evaluate", "", f.response)
				f.call(t, f.finance, "answer", eval.Review, f.response)
				q, err := f.s.loadReview(f.ship, f.response.ID)
				if err != nil || q == nil {
					t.Fatal(err)
				}
				f.response.Version = q.Version
				out = f.call(t, f.ship, "check", "", protocolInput{ID: q.ID, Version: q.Version, protocolRequest: protocolRequest{Subject: in.Subject}})
			}
			var unchanged int
			err := f.db.QueryRow("SELECT count(*) FROM dispatches WHERE status='queued' AND id IN(7001,7002)").Scan(&unchanged)
			decision := out.Decision == tc.decision
			explanation := strings.Contains(out.Summary, tc.reason) && !strings.Contains(out.Summary, "7002")
			effects := err == nil && unchanged == 2
			t.Logf("decision=%t explanation=%t effects=%t (%s) %s", decision, explanation, effects, out.Decision, out.Summary)
			if !decision || !explanation || !effects {
				t.Fail()
			}
		})
	}
}

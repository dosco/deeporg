// Baseline for the preserved shared conversation implementation only.
// Use the Go overlay in continuous-threads.md to run this in package serv.
// Keep this separate from the service suite. These measurements characterize
// the old path and make no latency assertions about future implementations.
package serv

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	jwt "github.com/golang-jwt/jwt/v5"
)

type threadSamples []time.Duration

func (samples threadSamples) percentiles() string {
	slices.Sort(samples)
	ms := func(p int) float64 {
		return float64(samples[(p*len(samples)+99)/100-1]) / float64(time.Millisecond)
	}
	return fmt.Sprintf("%.2f/%.2f", ms(50), ms(95))
}

func measureSharedRead(t *testing.T, s *graphjinService, ctx context.Context, room string, after int64, want int) (time.Duration, int) {
	t.Helper()
	start := time.Now()
	v, err := s.readConversation(ctx, room, after, 0, 50)
	if err != nil || len(v.Messages) != want {
		t.Fatalf("page length %d, want %d, err %v", len(v.Messages), want, err)
	}
	raw := jsonText(v)
	elapsed := time.Since(start)
	for _, msg := range v.Messages {
		if msg.AuthorID == "" {
			t.Fatal("withheld row in baseline")
		}
	}
	return elapsed, len(raw)
}

func TestMeasureSharedRoom(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	d := s.workspaceDirectory
	ids := []string{f.member.owner()}
	for i := 1; i < 12; i++ {
		login := externalWorkspaceContext(t, s, jwt.MapClaims{"sub": fmt.Sprintf("reader%d", i)})
		p, _, err := s.workspaceMemberships(login)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.setMember(t.Context(), f.owner.ID, p.id, "member", 0); err != nil {
			t.Fatal(err)
		}
		m, err := d.memberships(t.Context(), p)
		if err != nil || len(m) != 1 {
			t.Fatal(m, err)
		}
		ids = append(ids, m[0].owner())
	}
	sender, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	type sample struct {
		room              conversationView
		send, full, delta threadSamples
		size, partial     int
	}
	var rooms []*sample
	for _, n := range []int{2, 6, 13} {
		v, err := s.createConversation(sender, conversationChange{Title: fmt.Sprintf("Dispatch %d", n), Recipients: ids[:n-1]})
		if err != nil {
			t.Fatal(err)
		}
		rooms = append(rooms, &sample{room: v})
	}
	// Alternate room sizes. Warm up with 50 messages, then time one
	// send and two alternative reads per iteration on a single process.
	for i := 1; i <= 150; i++ {
		for _, r := range rooms {
			v := r.room
			req := conversationChange{ID: v.ID, Version: v.Version, Content: strings.Repeat("x", 128), ClientID: fmt.Sprint(i)}
			start := time.Now()
			ack, err := s.sendConversationMessage(sender, req)
			elapsed := time.Since(start)
			if err != nil || ack.Message.Seq != int64(i) {
				t.Fatal(err, i)
			}
			if i <= 50 {
				continue
			}
			r.send = append(r.send, elapsed)
			full, size := measureSharedRead(t, s, reader, v.ID, 0, 50)
			delta, partial := measureSharedRead(t, s, reader, v.ID, int64(i-1), 1)
			r.full = append(r.full, full)
			r.delta = append(r.delta, delta)
			r.size, r.partial = size, partial
		}
	}
	for _, r := range rooms {
		view, err := s.conversationFor(reader, r.room.ID)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%d members p50/p95 ms send %s page %s delta %s bytes %d vs %d", len(view.Members), r.send.percentiles(), r.full.percentiles(), r.delta.percentiles(), r.size, r.partial)
	}
}

func TestMeasureBotPage(t *testing.T) {
	f := newSupportFixture(t)
	s := f.svc
	bot := f.publishSupportBot(t)
	old := newGraphJinLeadRunner
	t.Cleanup(func() { newGraphJinLeadRunner = old })
	newGraphJinLeadRunner = func(_ *graphjinService, _ gjagent.Config, _ graphjinAgentRunner) (graphjinAgentRunner, error) {
		return supportBaselineRunner{s}, nil
	}
	sender, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	v, err := s.createConversation(sender, conversationChange{Title: "Busy room", Recipients: []string{f.member.owner()}})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 25; i++ {
		ack, err := s.sendConversationMessage(sender, conversationChange{ID: v.ID, Version: v.Version,
			Content: "Which open ticket is due?", ClientID: fmt.Sprint(i), BotID: bot})
		if err != nil || ack.BotError != "" {
			t.Fatal(err, ack.BotError)
		}
	}
	// The last message is always an audited bot answer. Exclude setup,
	// model execution and one warm-up read of each page shape.
	for _, after := range []int64{0, 48, 49} {
		var latency threadSamples
		var size int
		for i := 0; i < 31; i++ {
			elapsed, n := measureSharedRead(t, s, reader, v.ID, after, 50-int(after))
			size = n
			if i > 0 {
				latency = append(latency, elapsed)
			}
		}
		t.Logf("%d posts including bot replies p50/p95 ms %s bytes %d", 50-after, latency.percentiles(), size)
	}
}

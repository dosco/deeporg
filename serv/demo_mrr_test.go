package serv

import (
	"encoding/json"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func TestMRRGuideLetsRequesterFillAnEmptyDraft(t *testing.T) {
	s, _, _ := newMetricServiceWithConfig(t, func(c *Config) {
		workMetricConfig(c)
		c.ReviewRoutes = []ReviewRoute{{Name: "Finance", Group: "Finance leads"}}
	})
	requester := metricMember(demoMRROwner, demoMRRAccount)
	guide := mrrGuide{s: s, ctx: requester}
	if err := guide.act("start", ""); err != nil {
		t.Fatal(err)
	}

	// A provider can ask the question in its answer while leaving the
	// structured draft fields empty. The requester still has to send it.
	withScriptedAgentRunner(t, &scriptedAgentRunner{resp: gjagent.Response{
		Status: gjagent.StatusNeedsClarification, Answer: "Should we count overdue subscriptions?",
	}})
	h := &HttpService{}
	h.Store(s)
	post := func(instruction string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"thread_id": demoMRRThread, "instruction": instruction})
		w := postThreadTurn(t, h, requester, string(body), false)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	post("What else is due this week?")
	view, err := guide.view()
	if err != nil || view.Step != "draft" || view.Request != "" || view.Prompt != demoMRRRequest {
		t.Fatalf("unrelated chat should not start the review: %+v (%v)", view, err)
	}
	post(view.Prompt)

	view, err = guide.view()
	if err != nil || view.Step != "send" || view.Request == "" || view.Draft != "" || view.review != nil {
		t.Fatalf("want an editable draft with no sent review, got %+v (%v)", view, err)
	}
	if err = guide.act("send", ""); err == nil {
		t.Fatal("sent a blank question")
	}
	if err = guide.act("send", "Should we count overdue subscriptions?"); err != nil {
		t.Fatal(err)
	}
	request := view.Request
	post("Show me this week’s open tickets.")
	post(demoMRRRequest)
	view, err = guide.view()
	if err != nil || view.Request != request || view.Step != "authorize" || view.Route != "Finance" || view.review.Delegation != nil {
		t.Fatalf("want a sent question waiting for authorization, got %+v (%v)", view, err)
	}
}

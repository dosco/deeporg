package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
)

func TestCommunityGuides(t *testing.T) {
	c := DefaultOperatingContext(time.Now())
	c.Label = &OperatingLabel{ID: "east", Name: "East"}
	c.Organization = &OrganizationProfile{Sections: map[string][]OrganizationEntry{"teams": {{Name: "Review"}}}}
	if len(c.guides()) != 1 {
		t.Fatal("community available before authorization")
	}
	c.Community = []BusinessDefinition{}
	for i := 0; i < 13; i++ {
		c.Community = append(c.Community, BusinessDefinition{Name: fmt.Sprintf("Circle %d", i), Meaning: fmt.Sprintf("Field group %d", i), Category: "Participants"})
	}
	docs := []SkillDoc{{ID: "Organization_Onboarding", Content: "shadow"}, {ID: "custom"}}
	skills := c.withGuides(docs)
	if len(skills) != 3 || skills[0].Content != setupGuide.content || skills[1].Content != communityGuide.content || skills[2].ID != "custom" || docs[0].Content != "shadow" {
		t.Fatal("skill catalog shadowed or mutated")
	}
	v := c.organizationView()
	if len(v.Sections["community"]) != 12 || len(v.Sections["community_2"]) != 1 || len(c.Organization.Sections) != 1 {
		t.Fatal("unbounded or mutated organization")
	}
	if prompt := fmt.Sprint(c.PromptFor("What does Circle 12 mean?")); !strings.Contains(prompt, "Field group 12") || strings.Contains(prompt, "Field group 0") {
		t.Fatal(prompt)
	}
	if prompt := fmt.Sprint(c.Prompt()); strings.Contains(prompt, "Field group") || !strings.Contains(prompt, "community_2") {
		t.Fatal(prompt)
	}
	observed := ""
	for _, tool := range c.tools(func(v ...any) { observed = fmt.Sprint(v...) }) {
		if tool.Name != toolOrganization {
			continue
		}
		response, err := tool.Handler(map[string]ax.Value{"section": "community_2"})
		if err != nil || !strings.Contains(fmt.Sprint(response), "Field group 12") || strings.Contains(fmt.Sprint(response), "Field group 0") {
			t.Fatal("wrong section", response, err)
		}
	}
	if !strings.Contains(observed, "Field group 12") {
		t.Fatal("missing organization evidence")
	}
	raw, err := json.Marshal(c)
	if err != nil || strings.Contains(string(raw), "Field group") || c.Worker().Community != nil {
		t.Fatal("community index retained", err)
	}
}

func TestCommunitySkillDiscovery(t *testing.T) {
	c := DefaultOperatingContext(time.Now())
	c.Label = &OperatingLabel{Name: "North"}
	c.Community = []BusinessDefinition{{Category: "Local practice", Name: "Orientation", Meaning: "Welcome circle"}}
	lead := &feedbackLead{}
	resp := lead.run(t, Config{ReadOnly: true}, Request{Instruction: "What practices have we published?", Operating: c},
		leadCode(`console.log(await discover({skills:["community_knowledge"]}))`),
		leadCode(`const info=await get_organization({section:"community"})`),
		leadCode(`await final("Name the practice",info)`), leadReply(StatusAnswered, "Welcome circle"))
	prompts := lead.client.requests
	if len(prompts) < 4 || strings.Contains(prompts[0], "Welcome circle") || !strings.Contains(prompts[1], "Never silently remember") || !strings.Contains(prompts[2], "Welcome circle") || resp.Answer != "Welcome circle" {
		t.Fatalf("community discovery failed after %d model calls", len(prompts))
	}
}

package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func TestPrivateLegacyInventory(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	s.conf().Memory.Enabled = true
	owner, reader := f.scoped(t, f.manager), f.scoped(t, f.reader)
	store := newArtifactControlPlane(s)
	prior := workspaceScope(owner)
	prior.label = ""
	legacy := context.WithValue(owner, workspacePolicyKey{}, prior)
	for _, input := range []map[string]any{{"kind": "memory", "content": "UnclassifiedSecret"}, {"kind": "saved_query", "name": "prior", "content": "query { orders { count_id } }"}} {
		row, err := store.upsertArtifact(legacy, core.ManagedMutationRoot{Table: artifactsRootTable, Operation: "insert", Input: input})
		if err != nil {
			t.Fatal(err)
		}
		id := stringMapValue(row, "id")
		if hidden, err := s.internalArtifactStoreRow(owner, id); hidden != nil || err != nil {
			t.Fatal("unclassified private item is visible", err)
		}
		inventory, err := s.legacyContext(owner, nil)
		if err != nil || len(inventory.Items) != 1 || strings.Contains(fmt.Sprint(inventory), "UnclassifiedSecret") {
			t.Fatal("legacy inventory", inventory, err)
		}
		if other, err := s.legacyContext(reader, nil); err != nil || len(other.Items) != 0 {
			t.Fatal("another owner saw legacy metadata", other, err)
		}
		cmd := &legacyEdit{ID: id, Revision: inventory.Items[0].Revision, AccessRevision: inventory.AccessRevision}
		if _, err := s.legacyContext(reader, cmd); err == nil {
			t.Fatal("another member could assign the item")
		}
		if _, err := s.legacyContext(withAgentCaller(owner), cmd); err == nil {
			t.Fatal("agent could reclassify old content")
		}
		cmd.Revision++
		if _, err := s.legacyContext(owner, cmd); !errors.Is(err, errOperatingConflict) {
			t.Fatal("stale claim", err)
		}
		cmd.Revision--
		if rest, err := s.legacyContext(owner, cmd); err != nil || len(rest.Items) != 0 {
			t.Fatal("classification", cmd, rest, err)
		}
		if input["kind"] == artifactKindSavedQuery {
			id = scopedArtifactID(owner, f.owner.owner(), artifactKindSavedQuery, "prior")
			if id == cmd.ID {
				t.Fatal("legacy query kept an unscoped ID")
			}
		}
		current, err := s.internalArtifactStoreRow(owner, id)
		if err != nil || current == nil || stringMapValue(current, "label_scope") == "" {
			t.Fatal("missing classified item", err)
		}
		if _, err := s.legacyContext(owner, cmd); err == nil {
			t.Fatal("duplicate claim")
		}
	}
}

func TestRunContextInspector(t *testing.T) {
	f := newShareFixture(t)
	s := f.svc
	c := f.scoped(t, f.manager)
	req := gjagent.Request{}
	if e := s.ensureOperating(c, &req); e != nil {
		t.Fatal(e)
	}
	op := req.Operating
	op.Personal = map[string]string{"zone": "Asia/Tokyo"}
	op.Origins = map[string]string{"zone": "account", "personal.zone": "personal"}
	rec := newRunAudit(c, s.conf().storeVersion, auditInputs{LabelKey: op.LabelKey})
	ctx := context.WithValue(c, contextInspectorKey{}, rec)
	inspectOperating(ctx, op, "lead", "")
	inspectOperating(context.WithValue(ctx, auditDelegateKey{}, 1), op.Worker(), "worker", "")
	row := map[string]any{"owner_id": f.owner.owner(), "account_id": f.owner.account(), "label_scope": op.LabelKey, "execution_audit": rec.snapshot()}
	view := s.threadAuditView(c, row)
	if view == nil || len(view.Context) != 2 || view.Context[0].Origins["personal.zone"] != "personal" || view.Context[1].Origins["zone"] != "account" {
		t.Fatal(view)
	}
	raw, _ := json.Marshal(view.Context[1])
	if strings.Contains(string(raw), "Tokyo") || strings.Contains(string(raw), "personal.zone") || strings.Contains(string(raw), op.LabelKey) {
		t.Fatal(string(raw))
	}
	scope := workspaceScope(c)
	scope.version += "changed"
	changed := s.threadAuditView(context.WithValue(c, workspacePolicyKey{}, scope), row)
	if changed != nil && len(changed.Context) > 0 {
		t.Fatal("context visible after permissions changed")
	}
	other := s.threadAuditView(f.scoped(t, f.reader), row)
	if other != nil && len(other.Context) > 0 {
		t.Fatal("owner snapshot visible to teammate")
	}
}

func TestDefinitionQualityFindings(t *testing.T) {
	s, _, _ := newMetricService(t)
	f := newShareFixtureWithService(t, s)
	ctx := f.scoped(t, f.manager)
	snap := s.metricCatalog(ctx)
	var id string
	for _, c := range snap.Cards {
		if c.TableName == "subscriptions" && c.ColumnName == "mrr_cents" && c.Kind == "column" {
			id = c.ID
		}
	}
	if id == "" {
		t.Fatal("column not found")
	}
	record := definitionRecord{Entry: gjagent.BusinessDefinition{CardID: id, Name: "Donations", Meaning: "Contributions", Unit: "kg"}, PublishedAt: s.operatingNow().AddDate(-1, 0, 0), Publisher: "prior"}
	b := definitionBook{Published: map[string]definitionRecord{"donations": record}}
	v := s.definitionView(ctx, "", b, snap)
	report, err := s.definitionQuality(ctx, snap, b, v)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"unit_conflict", "review_due", "missing_definition"} {
		if !strings.Contains(fmt.Sprint(report.Issues), want) {
			t.Fatal(want, report)
		}
	}
}

func TestOrganizationTypes(t *testing.T) {
	for _, tc := range []struct{ name, activity, zone string }{
		{"Faith community", "Evening prayer", "Africa/Accra"},
		{"Mutual aid nonprofit", "Volunteer rota", "America/Toronto"},
		{"Virtual collective", "Remote assembly", "Asia/Tokyo"},
		{"Research network", "Observation window", "Europe/Paris"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layer := operatingLayer{operatingSettings: operatingSettings{Values: map[string]string{"description": tc.name, "business_model": "Members coordinate the program"}, Sections: map[string][]gjagent.OrganizationEntry{"offerings": {{Name: tc.activity, Description: "Open to members"}}}}}
			if err := validateOrganization(layer.operatingSettings, true); err != nil {
				t.Fatal(err)
			}
			layers := operatingLayers{"organization": layer, "account": {operatingSettings: operatingSettings{Values: map[string]string{"zone": tc.zone}, Events: []gjagent.CalendarEvent{{Name: tc.activity, Date: "2026-06-01", Repeat: "weekly"}}}}}
			op := layers.resolve(time.Date(2026, 6, 8, 10, 0, 0, 0, time.UTC))
			for _, projection := range []*gjagent.OperatingContext{op, op.Worker()} {
				raw, _ := json.Marshal(projection.Prompt())
				if !strings.Contains(string(raw), tc.activity) || !strings.Contains(string(raw), tc.name) {
					t.Fatal(string(raw))
				}
			}
		})
	}
}

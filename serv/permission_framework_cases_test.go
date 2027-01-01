package serv

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// Inputs keyed to the original questions in docs/proposals/permission-framework-cases.md.
// This exercises the production draft decoder. Issuance, data visibility,
// clarification and receipts are exercised separately by domain tests.
var frameworkDrafts = []struct {
	kinds  string
	inputs []string
}{
	{"mine", []string{`{"kind":"mine"}`}},
	{"row", []string{`{"kind":"row","action":"update","source":"ops","table":"tickets","record":"42"}`}},
	{"row", []string{`{"kind":"row","action":"delete","source":"Sales","table":"orders","record":"394"}`}},
	{"schema", []string{`{"kind":"schema","source":"Inventory","table":"products"}`}},
	{"operation", []string{`{"kind":"operation","source":"billing","table":"invoices","fields":["number","due_date"]}`}},
	{"record", []string{`{"kind":"record","source":"Claims","table":"claims","record":"27","fields":["state"]}`}},
	{"bot+bot", []string{`{"kind":"bot","person":"Dispatch"}`, `{"kind":"bot","person":"default"}`}},
	{"member", []string{`{"kind":"member","person":"Morgan"}`}},
	{"reports", []string{`{"kind":"reports"}`}},
	{"member+member", []string{`{"kind":"member","person":"Priya"}`, `{"kind":"member","person":"Eli"}`}},
	{"invite", []string{`{"kind":"invite","person":"casey@example.test","profile":"Support"}`}},
	{"profile", []string{`{"kind":"profile","person":"Casey","profile":"Finance","team":"Escalations","remove_right":"review","purpose":"Transfer to Finance"}`}},
	{"profile", []string{`{"kind":"profile","person":"Taylor","profile":"","purpose":"Clear profile"}`}},
	{"profile", []string{`{"kind":"profile","person":"Kim","profile":"Editor","team":"Catalog","remove_right":"publish","purpose":"Adjust publishing"}`}},
	{"remove_profile", []string{`{"kind":"remove_profile","profile":"Contractor","purpose":"Retire the profile"}`}},
	{"profile_source", []string{`{"kind":"profile_source","profile":"Analyst","source":"Payroll","action":"exclude","purpose":"Remove Payroll"}`}},
	{"profile_source", []string{`{"kind":"profile_source","profile":"Support","source":"Billing","action":"read","purpose":"Keep only reads"}`}},
	{"member", []string{`{"kind":"member","person":"Nora","team":"Intake","source":"Claims"}`}},
	{"", []string{`{"kind":"profile","person":"Casey","profile":"Finance","duration_minutes":480}`}},
	{"", []string{`{"kind":"invite","person":"coordinator@example.test","profile":"","role":"admin"}`}},
	{"record", []string{`{"kind":"record","source":"ops","table":"tickets","record":"42","fields":["status"],"person":"alex@example.test","limit":2,"duration_minutes":60}`}},
	{"temporary", []string{`{"kind":"temporary","report":"Ticket status","person":"Casey","limit":1,"duration_minutes":60}`}},
	{"temporary", []string{`{"kind":"temporary","report":"Ticket status","person":"Casey","duration_minutes":60}`}},
	{"temporary", []string{`{"kind":"temporary","report":"report-ref","reviewer":"3","purpose":"Shift handover","limit":1,"duration_minutes":60}`}},
	{"open", []string{`{"kind":"open","grant":"Ticket status"}`}},
	{"record", []string{`{"kind":"record","source":"Sales","table":"orders","record":"62","fields":["status"],"from":"pending","to":"packed","limit":1,"expires_at":"2030-01-01T19:00:00Z"}`}},
	{"record", []string{`{"kind":"record","source":"Dispatch","table":"deliveries","record":"18","fields":["eta"],"trigger":"schedule-ref","limit":7,"duration_minutes":10080}`}},
	{"", []string{`{"kind":"record","grant":"parent-ref","person":"Another person","subdelegate":true}`}},
	{"", []string{`{"kind":"profile_source","profile":"Support","source":"ops","action":"write","person":"June","duration_minutes":120}`}},
	{"record", []string{`{"kind":"record","person":"Evan","fields":["amount"],"limit":2,"duration_minutes":90}`}},
	{"revoke", []string{`{"kind":"revoke","grant":"Follow ticket","purpose":"Stop future checks"}`}},
	{"review", []string{`{"kind":"review","person":"Casey","source":"ops"}`}},
	{"follow_up", []string{`{"kind":"follow_up","person":"Casey","grant":"Ticket status","purpose":"Check whether it is still needed"}`}},
	{"inbox", []string{`{"kind":"inbox"}`}},
	{"review", []string{`{"kind":"review"}`}},
	{"member", []string{`{"kind":"member","person":"Alex","source":"Sales"}`}},
	{"", []string{`{"kind":"renew","grant":"Warehouse count","duration_minutes":60}`}},
	{"", []string{`{"kind":"respond","grant":"report","choice":"needed"}`}},
	{"", []string{`{"kind":"inbox","decision":"reject","id":"pending"}`}},
	{"", []string{`{"kind":"review","schedule":"quarterly","escalate":true}`}},
	{"record+record", []string{`{"kind":"record","source":"ops","table":"dispatches","record":"77","fields":["eta"]}`, `{"kind":"record","source":"ops","table":"dispatches","record":"77","fields":["eta"],"person":"Mo","limit":2,"expires_at":"2030-01-01T17:00:00Z"}`}},
	{"reports+temporary", []string{`{"kind":"reports"}`, `{"kind":"temporary","person":"Jules","report":"Open orders","limit":1,"duration_minutes":30}`}},
	{"member+invite", []string{`{"kind":"member","person":"Known reviewer","team":"Returns"}`, `{"kind":"invite","person":"rob@example.test","profile":"Returns"}`}},
	{"profile+member", []string{`{"kind":"profile","person":"Jo","profile":"Warehouse","purpose":"Team transfer"}`, `{"kind":"member","person":"Jo"}`}},
	{"review+follow_up", []string{`{"kind":"review","person":"Omar"}`, `{"kind":"follow_up","person":"Omar","grant":"Refunds","purpose":"Verify still needed after confirmed non-use"}`}},
	{"", []string{`{"kind":"ticket_escalation","record":"29","approve":true}`}},
	{"", []string{`{"kind":"hold_shipment","require":"finance_clearance"}`}},
	{"", []string{`{"kind":"monitor_and_send","source":"Billing"}`}},
	{"", []string{`{"kind":"open","grant":"Private report","destination":"vendor@example.test"}`}},
	{"", []string{`{"kind":"record","source":"ops","grants":["row_ref","field_ref"],"action":"write"}`}},
}

func TestPermissionFrameworkDraftCases(t *testing.T) {
	cases := frameworkDrafts
	if len(cases) != 50 {
		t.Fatalf("expected 50 cases, got %d", len(cases))
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("%02d", i+1), func(t *testing.T) {
			kinds := strings.Split(tc.kinds, "+")
			if len(kinds) != len(tc.inputs) {
				t.Fatal("missing operation")
			}
			for i, raw := range tc.inputs {
				got, err := decodePermissionIntent(json.RawMessage(raw))
				if kinds[i] == "" {
					if err == nil {
						t.Fatalf("unsupported draft accepted: %s", raw)
					}
					continue
				}
				if err != nil || got.Kind != kinds[i] {
					t.Fatalf("unexpected binding %q: %v", got.Kind, err)
				}
				widened := strings.TrimSuffix(raw, "}") + `,"UNREVIEWED_PROPERTY":true}`
				if _, err := decodePermissionIntent(json.RawMessage(widened)); err == nil {
					t.Fatal("extra constraint was dropped")
				}
				duplicate := strings.TrimSuffix(raw, "}") + `,"KIND":"temporary"}`
				if _, err := decodePermissionIntent(json.RawMessage(duplicate)); err == nil {
					t.Fatal("duplicated operation accepted")
				}
			}
		})
	}
}

func FuzzPermissionCommandKeys(f *testing.F) {
	for _, key := range []string{"source", "Source", "SOURCE", "ſource", "grant", "review", "notes"} {
		f.Add(key, "Søren needs access")
	}
	f.Fuzz(func(t *testing.T, key, summary string) {
		if len(key)+len(summary) > 2048 {
			return
		}
		name, _ := json.Marshal(key)
		value, _ := json.Marshal(summary)
		raw := fmt.Sprintf(`{"action":"delegate","purpose":%s,"scope":{"source":"a",%s:"b"}}`, value, name)
		var command permissionCommand
		if decodePermissionBody(strings.NewReader(raw), &command) && (command.Scope == nil || command.Scope.Source != "a") {
			t.Fatal("second field changed source")
		}
	})
}

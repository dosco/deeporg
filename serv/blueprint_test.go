package serv

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestBlueprintPackages(t *testing.T) {
	for _, name := range []string{"overdue-invoices", "ticket-backlog"} {
		if _, ok := blueprintByName(name); !ok {
			t.Fatal(name)
		}
	}
	for _, b := range blueprintCatalog {
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		var reordered map[string]any
		if err := json.Unmarshal(raw, &reordered); err != nil {
			t.Fatal(err)
		}
		pretty, _ := json.MarshalIndent(reordered, "", "  ")
		p, err := parseBlueprint(pretty)
		again, _ := json.Marshal(p)
		if err != nil || !bytes.Equal(raw, again) || p != b || p.digest() == "" || p.digest() != b.digest() {
			t.Fatal(string(raw), err)
		}
		p.Version = "2.0.0"
		if p.digest() == b.digest() {
			t.Fatal("version not pinned")
		}
	}
}

func TestBlueprintRejectsUnsafeInput(t *testing.T) {
	b, _ := blueprintByName("overdue-invoices")
	raw, _ := json.Marshal(b)
	replace := func(from, to string) string {
		if !strings.Contains(string(raw), from) {
			t.Fatal(from)
		}
		return strings.Replace(string(raw), from, to, 1)
	}
	for name, s := range map[string]string{
		"format":               replace("blueprint/v1", "blueprint/v2"),
		"version":              replace("1.0.0", "1.x"),
		"operation":            replace("report-count", "update"),
		"metric":               replace("published", "private"),
		"window":               replace("before", "exec"),
		"nested credentials":   replace(`"source":`, `"token":"secret","source":`),
		"embedded credentials": replace("invoice-review", "https://user:pass@host"),
		"duplicate":            replace(`"name":`, `"name":"other","name":`),
		"duplicate escaped":    replace(`"skill":`, `"\\u0073kill":"other","skill":`),
		"case":                 replace(`"id":`, `"ID":`),
		"collision":            replace("billing", "invoice-review"),
		"cycle":                replace(`"metric":"unpaid-invoices"`, `"metric":"report"`),
		"dependency":           replace(`"role":`, `"depends":["overdue-invoices"],"role":`),
		"trailing":             string(raw) + "{}",
		"null":                 replace(`"count"`, "null"),
		"large":                strings.Repeat(" ", maxBlueprintBytes) + string(raw),
		"invalid utf8":         string([]byte{255}),
	} {
		t.Run(name, func(t *testing.T) {
			if b, err := parseBlueprint([]byte(s)); err == nil || b != (blueprint{}) {
				t.Fatalf("accepted %#v", b)
			}
		})
	}
}

func FuzzParseBlueprint(f *testing.F) {
	for _, b := range blueprintCatalog {
		data, _ := json.Marshal(b)
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if b, err := parseBlueprint(data); err == nil {
			encoded, _ := json.Marshal(b)
			if again, err := parseBlueprint(encoded); err != nil || b != again {
				t.Fatal("unstable Blueprint")
			}
		}
	})
}

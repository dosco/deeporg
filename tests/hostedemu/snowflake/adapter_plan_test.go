package snowflake

import (
	"database/sql/driver"
	"strings"
	"testing"
)

func TestTranslationReusesOnlySQL(t *testing.T) {
	a := NewAdapter()
	for _, value := range []string{"first", "second"} {
		args := []driver.NamedValue{{Ordinal: 1, Value: value}}
		sql, got, err := a.TranslateRuntime("SELECT TO_VARCHAR(?)", args, nil)
		if err != nil || len(got) != 1 || got[0].Value != value || !strings.Contains(sql, "?") {
			t.Fatalf("translation %q %v: %v", sql, got, err)
		}
	}
	if a.plans.Len() != 1 {
		t.Fatal("expected one plan")
	}
	const ddl = "CREATE TABLE jobs (body VARIANT)"
	first, _, err := a.TranslateRuntime(ddl, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := a.TranslateDirect(ddl, nil, nil)
	if err != nil || first == second || !strings.Contains(second, "JSON") {
		t.Fatalf("direct input reused runtime translation %q, %q: %v", first, second, err)
	}
	if _, _, err := a.TranslateRuntime("", nil, nil); err == nil || a.plans.Len() != 3 {
		t.Fatal("invalid SQL was accepted or cached")
	}
}

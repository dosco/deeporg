package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gjeval "github.com/dosco/graphjin/agent/v4/eval"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func TestSeedFixtureDatesAndNumbers(t *testing.T) {
	f, err := readSeedFixture(strings.NewReader(`{
  "anchor":"2024-03-04",
  "batches":[{"table":"events","week_start":"week","date_prefixes":{"code":"RB-2006-0102"},
    "rows":[{"id":9007199254740993,"at":"2024-03-01T18:00:00Z","week":"2024-03-04",
    "code":"RB-2024-0301-003","notes":"2024-03-01"},{"at":null}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	cols := map[string][]core.TemporalColumn{"events": {{Name: "at"}}}
	if err := f.shiftDates(time.Date(2024, 3, 3, 23, 0, 0, 0, time.UTC), cols); err != nil {
		t.Fatal(err)
	}
	row := f.Batches[0].Rows[0]
	if row["at"] != "2024-02-29T18:00:00Z" || row["code"] != "RB-2024-0229-003" ||
		row["week"] != "2024-02-26" || row["notes"] != "2024-03-01" ||
		row["id"] != json.Number("9007199254740993") {
		t.Fatalf("shifted row: %#v", row)
	}
	row["at"] = "bad"
	if err := f.shiftDates(time.Now(), cols); err == nil {
		t.Fatal("accepted an invalid date")
	}
}

func TestSeedFixtureLegacyScriptsFailClearly(t *testing.T) {
	old := cpath
	t.Cleanup(func() { cpath = old })
	cpath = t.TempDir()
	if err := os.Mkdir(filepath.Join(cpath, "seed"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app.js", "app.json"} {
		if err := os.WriteFile(filepath.Join(cpath, "seed", name), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := sourceSeedFiles(); err == nil || !strings.Contains(err.Error(), "app.json") {
			t.Fatalf("expected migration guidance: %v", err)
		}
	}
}

func checkFixtureCounts(t *testing.T, inst gjeval.Instance, batches []seedBatch) {
	t.Helper()
	for _, b := range batches {
		doc, _, err := gql.From(b.Table).Select("count_id").Build()
		if err != nil {
			t.Fatal(err)
		}
		body, err := evalIntegrationGraphQL(inst.BaseURL(), inst.Headers(), doc.String())
		if err != nil {
			t.Fatal(err)
		}
		var resp struct {
			Data map[string][]struct {
				Count int `json:"count_id"`
			}
		}
		if err := json.Unmarshal(body, &resp); err != nil || len(resp.Data[b.Table]) != 1 || resp.Data[b.Table][0].Count != len(b.Rows) {
			t.Fatalf("%s expected %d rows, got %s (%v)", b.Table, len(b.Rows), body, err)
		}
	}
}

func TestJSONGeneratedWorldsBoot(t *testing.T) {
	t.Setenv("GRAPHJIN_EVAL_TOKEN", "")
	pack, err := packByName("logistics")
	if err != nil {
		t.Fatal(err)
	}
	clone, _ := cloneWorldSpec(cloneTestSchema(), cloneOptions{Rows: 12, Seed: 13}, "Clone")
	for _, world := range []worldSpec{buildWorld(pack, 13, 0, []string{PathologyNullableGaps}, ""), clone} {
		t.Run(world.Name, func(t *testing.T) {
			dir := t.TempDir()
			if err := writeWorld(world, dir); err != nil {
				t.Fatal(err)
			}
			inst, err := (evalEnvironment{}).Start(t.Context(), gjeval.EnvSpec{Target: gjeval.TargetDemo, ConfigPath: dir, Writable: true})
			if err != nil {
				t.Fatal(err)
			}
			defer inst.Close()
			checkFixtureCounts(t, inst, worldSeed(world).Batches)
		})
	}
}

func TestJSONFailedSeedCanRetry(t *testing.T) {
	t.Setenv("GRAPHJIN_EVAL_TOKEN", "")
	dir := t.TempDir()
	if err := extractDefaultDemo(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "seed", "app.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := readSeedFixture(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// The first insert commits before the second batch fails.
	bad := bytes.Replace(data, []byte(`"table": "users"`), []byte(`"table": "missing_users"`), 1)
	write := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	spec := gjeval.EnvSpec{Target: gjeval.TargetDemo, ConfigPath: dir, Writable: true}
	write(bad)
	inst, err := (evalEnvironment{}).Start(t.Context(), spec)
	if err == nil {
		inst.Close()
		t.Fatal("partial seed marked ready")
	}
	if !strings.Contains(err.Error(), "missing_users") {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "demo")); !os.IsNotExist(err) {
		t.Fatalf("failed provision left state: %v", err)
	}
	for _, seed := range [][]byte{data, bad} {
		// A valid manifest must suppress even a now-broken seed on the second boot.
		write(seed)
		inst, err := (evalEnvironment{}).Start(t.Context(), spec)
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer inst.Close()
			checkFixtureCounts(t, inst, f.Batches)
		}()
	}
}

func TestJSONCloneRunningDemo(t *testing.T) {
	t.Setenv("GRAPHJIN_EVAL_TOKEN", "")
	source := t.TempDir()
	if err := extractDefaultDemo(source); err != nil {
		t.Fatal(err)
	}
	spec := gjeval.EnvSpec{Target: gjeval.TargetDemo, ConfigPath: source, Writable: true, PinDataAnchor: "2024-02-29"}
	inst, err := (evalEnvironment{}).Start(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Close()
	t.Setenv("GRAPHJIN_EVAL_TOKEN", strings.TrimPrefix(inst.Headers()["Authorization"], "Bearer "))
	dir := t.TempDir()
	if _, err = runClone(t.Context(), cloneOptions{URL: inst.BaseURL(), Out: dir, Rows: 16, Seed: 23}, io.Discard); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAPHJIN_EVAL_TOKEN", "")
	data, err := os.ReadFile(filepath.Join(dir, "seed/app.json"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := readSeedFixture(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Batches) < 6 || bytes.Contains(data, []byte("Meridian Robotics")) {
		t.Fatalf("unexpected clone, %d tables", len(f.Batches))
	}
	spec.ConfigPath = dir
	clone, err := (evalEnvironment{}).Start(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	defer clone.Close()
	checkFixtureCounts(t, clone, f.Batches)
}

package serv

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// A file is rebuilt from a supported template and two explicitly portable
// inputs. Never marshal the assignment, its trial or its local dependencies.
type blueprintFile struct {
	Format       string             `json:"format"`
	Template     string             `json:"template"`
	Blueprint    blueprint          `json:"blueprint"`
	Maximum      int                `json:"maximum"`
	Dependencies []string           `json:"dependencies"`
	Examples     []blueprintExample `json:"examples"`
	Digest       string             `json:"digest,omitempty"`
}

type blueprintExample struct {
	Earlier int  `json:"earlier"`
	OnDate  int  `json:"on_date"`
	Later   int  `json:"later"`
	Count   int  `json:"count"`
	Passed  bool `json:"passed"`
}

const maxBlueprintMaximum = 1_000_000_000

var errBlueprintFile = errors.New("This file is incomplete, altered or needs a different Blueprint version. Choose the original DeepORG export.")

func makeBlueprintFile(template, name string, maximum int) (blueprintFile, error) {
	var empty blueprintFile
	base, ok := blueprintByName(template)
	if template == publishedCountTemplate.Name {
		base, ok = publishedCountTemplate, true
	}
	if !ok || maximum < 0 || maximum > maxBlueprintMaximum {
		return empty, errBlueprintFile
	}
	if _, exists := blueprintByName(name); exists {
		return empty, errBlueprintName
	}
	b := base
	b.Name = name
	raw, _ := json.Marshal(b)
	if _, err := parseBlueprint(raw); err != nil {
		return empty, errBlueprintName
	}
	// The revisions identify portable contracts. Recipients select their own
	// skill and calculation revisions under their current access.
	f := blueprintFile{Format: "deeporg.report/v1", Template: template, Blueprint: b, Maximum: maximum,
		Dependencies: []string{"template/" + template + "@" + base.digest(), "skill/" + b.Role.Skill + "@" + base.Version, "metric/" + b.Metric.ID + "@" + base.Version, "operation/" + b.Result.Operation + "@" + base.Version}}
	f.Examples = []blueprintExample{
		{Earlier: maximum, Count: maximum, Passed: true},
		{Earlier: maximum + 1, Count: maximum + 1, Passed: false},
		{OnDate: 1, Later: 1, Count: 2, Passed: maximum >= 2},
	}
	if b.Metric.Window == "before" {
		f.Examples[2].Count = 0
		f.Examples[2].Passed = true
	}
	f.Digest = documentHash(f)
	return f, nil
}

// Rehearse fixed synthetic buckets with no service or database. The local
// generator supplies boundary and negative cases even for an unknown author.
func (f blueprintFile) rehearse() error {
	for _, e := range f.Examples {
		count := e.Earlier
		if f.Blueprint.Metric.Window == "all" {
			count += e.OnDate + e.Later
		}
		passed, err := blueprintPasses(fmt.Sprint(count), f.Maximum)
		if err != nil || count != e.Count || passed != e.Passed {
			return errBlueprintFile
		}
	}
	return nil
}

func (f blueprintFile) text() string {
	raw, _ := json.MarshalIndent(f, "", "  ")
	return string(raw)
}

func inspectBlueprintFile(raw []byte) (blueprintFile, error) {
	var empty, f blueprintFile
	if len(raw) > maxBlueprintBytes || json.Unmarshal(raw, &f) != nil {
		return empty, errBlueprintFile
	}
	expected, err := makeBlueprintFile(f.Template, f.Blueprint.Name, f.Maximum)
	if err != nil {
		return empty, err
	}
	// The v1 envelope has a canonical field order. Comparing the complete
	// encoding rejects aliases, duplicate or missing keys and hidden payloads.
	var compact bytes.Buffer
	encoded, _ := json.Marshal(expected)
	if json.Compact(&compact, raw) != nil || !bytes.Equal(compact.Bytes(), encoded) || expected.rehearse() != nil {
		return empty, errBlueprintFile
	}
	return expected, nil
}

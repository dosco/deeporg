package serv

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// V1 supports one read-only report. Role, skill and metric are local
// requirements, never executable content or IDs from the publisher's store.
// The only edges are role -> skill and result -> metric. This closed shape
// makes cycles and arbitrary dependency resolution impossible.
type blueprint struct {
	Format  string `json:"format"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Role    struct {
		ID    string `json:"id"`
		Skill string `json:"skill"`
	} `json:"role"`
	Metric struct {
		ID        string `json:"id"`
		Source    string `json:"source"`
		Aggregate string `json:"aggregate"`
		Window    string `json:"window"`
	} `json:"metric"`
	Result struct {
		ID        string `json:"id"`
		Operation string `json:"operation"`
		Metric    string `json:"metric"`
	} `json:"result"`
}

const maxBlueprintBytes = 8192

var (
	blueprintID      = regexp.MustCompile("^[a-z][a-z0-9]*(-[a-z0-9]+)*$")
	blueprintVersion = regexp.MustCompile("^(0|[1-9][0-9]{0,5})([.](0|[1-9][0-9]{0,5})){2}$")
	errBlueprint     = errors.New("invalid or unsupported Blueprint")
	//go:embed blueprints/*.json blueprints/templates/*.json
	blueprintFiles   embed.FS
	blueprintCatalog = builtinBlueprints()
	// This template is only a starting point for lessons. It reserves no
	// new names in existing private libraries.
	publishedCountTemplate = bundledBlueprint("templates/", "published-count")
)

// encoding/json normally accepts repeated keys and case-insensitive field
// aliases. Reject both before decoding. The schema has exactly two levels
// of objects and only string leaves. Never echo untrusted input in errors.
func blueprintObject(d *json.Decoder, nested bool) bool {
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return false
	}
	keys := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		k, ok := key.(string)
		if err != nil || !ok || !blueprintID.MatchString(k) || keys[k] {
			return false
		}
		keys[k] = true
		if !nested && (k == "role" || k == "metric" || k == "result") {
			if !blueprintObject(d, true) {
				return false
			}
		} else {
			value, err := d.Token()
			if _, ok := value.(string); err != nil || !ok {
				return false
			}
		}
	}
	end, err := d.Token()
	return err == nil && end == json.Delim('}')
}

func parseBlueprint(raw []byte) (blueprint, error) {
	if len(raw) > maxBlueprintBytes || !utf8.Valid(raw) || !blueprintObject(json.NewDecoder(bytes.NewReader(raw)), false) {
		return blueprint{}, errBlueprint
	}
	var b blueprint
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&b) != nil || ensureJSONEOF(d) != nil || b.Format != "deeporg.blueprint/v1" || !blueprintVersion.MatchString(b.Version) ||
		b.Metric.Source != "published" || b.Metric.Aggregate != "count" || (b.Metric.Window != "before" && b.Metric.Window != "all") ||
		b.Result.Operation != "report-count" || b.Result.Metric != b.Metric.ID {
		return blueprint{}, errBlueprint
	}
	seen := map[string]bool{}
	for _, id := range []string{b.Name, b.Role.ID, b.Role.Skill, b.Metric.ID, b.Result.ID} {
		if len(id) > 48 || !blueprintID.MatchString(id) || seen[id] {
			return blueprint{}, errBlueprint
		}
		seen[id] = true
	}
	return b, nil
}

// The review pins the canonical fields, independent of JSON key order or
// whitespace. This identifies content. It does not authenticate a publisher.
func (b blueprint) digest() string { return documentHash("blueprint", b) }

func builtinBlueprints() []blueprint {
	entries, err := blueprintFiles.ReadDir("blueprints")
	if err != nil {
		panic(err)
	}
	var out []blueprint
	for _, entry := range entries {
		if !entry.IsDir() {
			out = append(out, bundledBlueprint("", strings.TrimSuffix(entry.Name(), ".json")))
		}
	}
	return out
}

func bundledBlueprint(dir, name string) blueprint {
	raw, err := blueprintFiles.ReadFile("blueprints/" + dir + name + ".json")
	if err != nil {
		panic(err)
	}
	b, err := parseBlueprint(raw)
	if err != nil || b.Name != name {
		panic(fmt.Sprintf("invalid bundled Blueprint %s", name))
	}
	return b
}

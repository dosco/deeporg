package agent

import (
	"errors"
	"slices"
	"strings"
)

// DocumentMaintenance is supplied by the owner through the service. It is
// deliberately outside WorkDocument and DocumentPatch. A draft cannot grant
// the author more authority, including when a revision is restored.
type DocumentMaintenance struct {
	Purpose     string   `json:"purpose"`
	Refresh     string   `json:"refresh"`
	Edits       string   `json:"edits"`
	Checkpoints string   `json:"checkpoints"`
	Protected   []string `json:"protected,omitempty"`
}

func (p DocumentMaintenance) Validate(d WorkDocument) error {
	if strings.TrimSpace(p.Purpose) == "" || len(p.Purpose) > 512 ||
		(p.Refresh != "manual" && p.Refresh != "chat" && p.Refresh != "scheduled") ||
		(p.Edits != "disabled" && p.Edits != "review" && p.Edits != "direct") ||
		(p.Checkpoints != "always" && p.Checkpoints != "on_change") || len(p.Protected) > len(d.Blocks) {
		return errors.New("invalid document maintenance policy")
	}
	for i, id := range p.Protected {
		if slices.Contains(p.Protected[:i], id) || !slices.ContainsFunc(d.Blocks, func(b DocumentBlock) bool { return b.ID == id }) {
			return errors.New("choose distinct existing blocks to protect")
		}
	}
	return nil
}

// Check the complete result, including changes after a concurrent edit.
// A protected view covers its source and the controls feeding that source.
func (p *DocumentMaintenance) CheckEdit(before, after WorkDocument) error {
	if p == nil {
		return nil
	}
	if p.Edits != "review" && p.Edits != "direct" {
		return errors.New("agent edits are disabled for this document")
	}
	for _, id := range p.Protected {
		if protectedContent(before, id) != protectedContent(after, id) {
			return errors.New("leave the protected block, its query and controls unchanged")
		}
	}
	return nil
}

func protectedContent(d WorkDocument, id string) string {
	for _, b := range d.Blocks {
		if b.ID != id {
			continue
		}
		for _, def := range d.Definitions {
			if def.ID != b.Source {
				continue
			}
			_, bindings, _ := def.Inspect()
			controls := map[string]DocumentBlock{}
			for _, c := range d.Blocks {
				if c.Control != nil {
					if _, ok := bindings[c.Control.Variable]; ok {
						controls[c.ID] = c
					}
				}
			}
			var dates *DocumentPeriod
			if bindings.Dated() {
				dates = d.Period
			}
			return stringify([]any{b, def, controls, dates})
		}
		return stringify(b)
	}
	return ""
}

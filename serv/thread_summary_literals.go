package serv

import (
	"regexp"
	"strings"
	"unicode"
)

// A conservative backstop for copied values. Work only on bounded message
// content, never JSON metadata such as the message sequence or role.
var shareLiteral = regexp.MustCompile(`(?i)(?:https?://|www\.)[^\s<>"']+|[\w.+-]+@[\w.-]+\.\w+|\p{Sc}\s*[0-9]+(?:[.,][0-9]+)*|\b[a-z]{2,12}[-_][0-9]{3,}\b|\b[0-9]{6,}\b`)

func compactShareText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// Don't turn a small amount like $1 into a ban on the number 12.
func containsShareLiteral(text, key string) bool {
	if key == "" {
		return false
	}
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	for start := 0; start < len(text); {
		offset := strings.Index(text[start:], key)
		if offset < 0 {
			return false
		}
		i := start + offset
		end := i + len(key)
		if (i == 0 || !digit(key[0]) || !digit(text[i-1])) &&
			(end == len(text) || !digit(key[len(key)-1]) || !digit(text[end])) {
			return true
		}
		start = i + 1
	}
	return false
}

// Check drafts and sender edits at preview and again on confirmation. An
// identifier already in the visible prefix isn't a new disclosure.
func (plan *shareAnalysis) copiesPrivateLiteral(summary string) bool {
	candidate := compactShareText(summary)
	var visible map[string]bool
	for _, msg := range plan.messages[plan.Readable:] {
		for _, value := range shareLiteral.FindAllString(msg.Content, -1) {
			key := compactShareText(value)
			if !containsShareLiteral(candidate, key) {
				continue
			}
			if visible == nil {
				visible = make(map[string]bool)
				for _, line := range plan.messages[:plan.Readable] {
					for _, public := range shareLiteral.FindAllString(line.Content, -1) {
						visible[compactShareText(public)] = true
					}
				}
			}
			if !visible[key] {
				return true
			}
		}
	}
	return false
}

package hostedemu

import (
	"strings"
	"unicode"
)

// informationalKeys removes PK, UNIQUE and FK clauses from the DuckDB
// storage DDL for standard warehouse tables. The original statement still
// feeds the warehouse catalog, so discovery sees the declared constraints.
func informationalKeys(ddl string) string {
	if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(ddl)), "CREATE TABLE ") {
		return ddl
	}
	open := strings.IndexByte(ddl, '(')
	if open < 0 {
		return ddl
	}
	start := open + 1
	var defs []string
	var words []ddlWord
	depth := 0
	for i := start; i < len(ddl); {
		c := ddl[i]
		switch {
		case c == '\'' || c == '"' || c == '`':
			end := ddlQuoteEnd(ddl, i)
			if depth == 0 {
				words = append(words, ddlWord{i, end, ""})
			}
			i = end
		case c == '(':
			if depth == 0 {
				words = append(words, ddlWord{i, i + 1, "("})
			}
			depth++
			i++
		case c == ')' && depth > 0:
			depth--
			if depth == 0 {
				words[len(words)-1].end = i + 1
			}
			i++
		case depth == 0 && (c == ',' || c == ')'):
			if def := withoutKeyClauses(ddl, start, i, words); def != "" {
				defs = append(defs, def)
			}
			if c == ')' {
				return ddl[:open+1] + strings.Join(defs, ", ") + ddl[i:]
			}
			i++
			start = i
			words = nil
		case depth == 0 && !unicode.IsSpace(rune(c)):
			end := i + 1
			for end < len(ddl) && !strings.ContainsRune(" \t\r\n(),`'\"", rune(ddl[end])) {
				end++
			}
			words = append(words, ddlWord{i, end, strings.ToUpper(ddl[i:end])})
			i = end
		default:
			i++
		}
	}
	return ddl
}

type ddlWord struct {
	start, end int
	text       string
}

func ddlQuoteEnd(s string, i int) int {
	q := s[i]
	for j := i + 1; j < len(s); j++ {
		if s[j] == q {
			if j+1 < len(s) && s[j+1] == q {
				j++
				continue
			}
			return j + 1
		}
		if s[j] == '\\' && q == '\'' {
			j++
		}
	}
	return len(s)
}
func withoutKeyClauses(s string, start, end int, words []ddlWord) string {
	word := func(i int) string {
		if i >= len(words) {
			return ""
		}
		return words[i].text
	}
	var out strings.Builder
	for i := 0; i < len(words); {
		begin := i
		if word(i) == "CONSTRAINT" {
			i += 2
		}
		switch {
		case word(i) == "PRIMARY" && word(i+1) == "KEY", word(i) == "FOREIGN" && word(i+1) == "KEY", word(i) == "UNIQUE":
			if begin == 0 {
				return ""
			} // a table-level constraint
			if word(i) == "UNIQUE" {
				i++
			} else {
				i += 2
			}
		case word(i) == "REFERENCES":
			if i+2 >= len(words) || word(i+2) != "(" {
				i = begin + 1
				continue
			}
			i += 3
		default:
			i = begin + 1
			continue
		}
		if word(i) == "NOT" && word(i+1) == "ENFORCED" {
			i += 2
		}
		out.WriteString(s[start:words[begin].start])
		start = words[i-1].end
	}
	out.WriteString(s[start:end])
	return strings.TrimSpace(out.String())
}

// IndexSQLFunction locates a function call outside SQL literals, quoted names
// and comments. Return a byte offset in the original text, including for UTF-8.
func IndexSQLFunction(sql, name string) int {
	for i := 0; i < len(sql); {
		switch ch := sql[i]; {
		case ch == '\'' || ch == '"' || ch == '`':
			i = ddlQuoteEnd(sql, i)
		case strings.HasPrefix(sql[i:], "--"):
			j := strings.IndexByte(sql[i+2:], '\n')
			if j < 0 {
				return -1
			}
			i += j + 3
		case strings.HasPrefix(sql[i:], "/*"):
			j := strings.Index(sql[i+2:], "*/")
			if j < 0 {
				return -1
			}
			i += j + 4
		case identByte(ch):
			start := i
			for i < len(sql) && identByte(sql[i]) {
				i++
			}
			if i < len(sql) && sql[i] == '(' && strings.EqualFold(sql[start:i], name) {
				return start
			}
		default:
			i++
		}
	}
	return -1
}

func identByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '$' || c >= 0x80
}

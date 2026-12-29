package graph

import "errors"

// ScalarDeclarations reads scalar declarations, including those without
// defaults, which the execution parser normally discards. Use lexer tokens
// so strings and comments cannot introduce bindings.
func ScalarDeclarations(query []byte) (map[string]string, error) {
	invalid := errors.New("expected distinct scalar variable declarations")
	l, err := lex(query)
	if err != nil {
		return nil, err
	}
	declared := map[string]string{}
	for i, token := range l.items {
		if token._type == itemObjOpen {
			break
		}
		if token._type != itemVariable {
			continue
		}
		name := string(token.val)
		if i+2 >= len(l.items) || l.items[i+1]._type != itemColon || l.items[i+2]._type != itemName || declared[name] != "" {
			return nil, invalid
		}
		next := i + 3
		if next < len(l.items) && l.items[next]._type == itemRequired {
			next++
		}
		if next >= len(l.items) {
			return nil, invalid
		}
		switch l.items[next]._type {
		case itemEquals, itemVariable, itemArgsClose:
		default:
			return nil, invalid
		}
		declared[name] = string(l.items[i+2].val)
	}
	return declared, nil
}

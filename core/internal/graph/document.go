package graph

import (
	"fmt"
	"slices"
)

// Document is an immutable operation. Only the parser and first-party
// builders can construct it. Its syntax tree stays inside the core module.
type Document struct {
	op *Operation
}

// NewOperation reserves space for the known fields of a built selection.
// Only the syntax tree should be reachable from the resulting Document.
func NewOperation(fields int) *Operation {
	op := new(Operation)
	if fields <= len(op.fieldsA) {
		op.Fields = op.fieldsA[:0]
	} else if fields <= MaxFields {
		op.Fields = make([]Field, 0, fields)
	}
	return op
}

func NewDocument(op *Operation) Document { return Document{op: op} }

func Unwrap(doc Document) *Operation { return doc.op }

// IsQuery reports whether the document is a read.
func (d Document) IsQuery() bool { return d.op != nil && d.op.Type == OpQuery }

// IsSubscription reports whether the document is a subscription.
func (d Document) IsSubscription() bool { return d.op != nil && d.op.Type == OpSub }

// String returns GraphQL with variable references intact.
func (d Document) String() string {
	if d.op == nil {
		return ""
	}
	return string(d.op.Query)
}

// ValidName accepts one identifier using the lexer's name rules.
func ValidName(name string) bool {
	for i, r := range name {
		if !isAlphaNumeric(r) || i == 0 && !isNameStart(r) {
			return false
		}
	}
	return name != ""
}

// AppendFragment expands one spread into the destination tree. Field IDs
// are local to the fragment, and its fields can be reused at other sites.
func AppendFragment(fields []Field, parent int32, fr Fragment) ([]Field, error) {
	if len(fields)+len(fr.Fields) > MaxFields {
		return nil, fmt.Errorf("too many fields (max %d)", MaxFields)
	}
	base := int32(len(fields))
	fields = append(fields, fr.Fields...)
	for i := range fr.Fields {
		f := &fields[int(base)+i]
		f.ID = base + int32(i)
		if f.ParentID == -1 {
			f.ParentID = parent
			if parent >= 0 {
				fields[parent].Children = append(fields[parent].Children, f.ID)
			}
		} else {
			f.ParentID += base
		}
		f.Args = slices.Clone(f.Args)
		f.Children = slices.Clone(f.Children)
		for j := range f.Children {
			f.Children[j] += base
		}
	}
	return fields, nil
}

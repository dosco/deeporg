package gql

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dosco/graphjin/core/v4/internal/graph"
)

// Argument is a named GraphQL value used by fields and directives.
type Argument struct {
	name  string
	value any
}

// Arg creates an argument. Scalars, Enum, Object, List, and decoded JSON
// objects and arrays are structural literals. Use Param or Bind to pass data
// separately from the operation text.
func Arg(name string, value any) Argument { return Argument{name, argumentValue(value)} }

func argumentValue(v any) any {
	return inputValue(v, 0)
}

func inputValue(v any, depth int) any {
	if column, ok := v.(interface{ ColumnName() string }); ok {
		return Enum(column.ColumnName())
	}
	if depth > graph.MaxFragmentDepth {
		return invalidRowArgument{fmt.Errorf("GraphQL argument too deeply nested")}
	}
	switch input := v.(type) {
	case map[string]any:
		fields := make([]Argument, 0, len(input))
		for _, key := range slices.Sorted(maps.Keys(input)) {
			fields = append(fields, Argument{key, inputValue(input[key], depth+1)})
		}
		return objectValue{fields}
	case []any:
		items := make([]any, len(input))
		for i, item := range input {
			items[i] = inputValue(item, depth+1)
		}
		return listValue{items}
	default:
		return v
	}
}

// Enum is an unquoted label such as asc, sum or a related column in an expression.
type Enum string

type objectValue struct{ fields []Argument }
type listValue struct{ items []any }

// Object preserves the order of fields, including multi-column order_by.
func Object(fields ...Argument) objectValue { return objectValue{slices.Clone(fields)} }

// List creates a list of GraphQL arguments.
func List(values ...any) listValue {
	items := make([]any, len(values))
	for i, v := range values {
		items[i] = argumentValue(v)
	}
	return listValue{items}
}

// Bind snapshots ordinary JSON data as a separate variable inside an argument.
func Bind(value any) operand { return bind(value) }

type directive struct {
	name string
	args []Argument
}

func addDirective(dirs []directive, name string, args []Argument) []directive {
	return append(slices.Clip(dirs), directive{name, slices.Clone(args)})
}

func (b *builder) literal(value any, depth int, defaults bool) *graph.Node {
	b.nodes++
	if b.err != nil || depth > graph.MaxFragmentDepth || b.nodes > graph.MaxFields*graph.MaxArguments {
		if b.err == nil {
			b.err = fmt.Errorf("GraphQL argument too large or deeply nested")
		}
		return &graph.Node{}
	}
	n := &graph.Node{}
	switch v := value.(type) {
	case afterName:
		if b.goal {
			return &graph.Node{Type: graph.NodeStr, Val: string(v)}
		}
		return b.variable(bind(Param(v)))
	case parsedLiteral:
		return v.node
	case invalidRowArgument:
		b.err = v.err
	case Param, operand:
		if defaults {
			b.err = fmt.Errorf("variable defaults must be literals")
			break
		}
		if val, ok := v.(operand); ok {
			return b.variable(val)
		}
		return b.variable(bind(v))
	case objectValue:
		n.Type = graph.NodeObj
		n.CMap = make(map[string]*graph.Node, len(v.fields))
		for _, a := range v.fields {
			if _, exists := n.CMap[a.name]; exists {
				b.err = fmt.Errorf("duplicate object key %q", a.name)
				break
			}
			child := b.literal(a.value, depth+1, defaults)
			child.Name, child.Parent = b.name(a.name), n
			n.CMap[a.name] = child
			n.Children = append(n.Children, child)
			if b.err != nil {
				break
			}
		}
	case listValue:
		n.Type = graph.NodeList
		for _, item := range v.items {
			child := b.literal(item, depth+1, defaults)
			child.Parent = n
			n.Children = append(n.Children, child)
			if b.err != nil {
				break
			}
		}
	case string:
		if !utf8.ValidString(v) {
			b.err = fmt.Errorf("invalid UTF-8 string argument")
		}
		n.Type, n.Val = graph.NodeStr, v
	case Enum:
		n.Type, n.Val = graph.NodeLabel, string(v)
		// The lexer accepts a dotted label in expression operands. Validate
		// each component separately so separators cannot introduce syntax.
		for part := range strings.SplitSeq(n.Val, ".") {
			b.name(part)
		}
		if strings.EqualFold(n.Val, "true") || strings.EqualFold(n.Val, "false") {
			b.err = fmt.Errorf("use a boolean argument for %q", v)
		}
	case bool:
		n.Type, n.Val = graph.NodeBool, strconv.FormatBool(v)
	case nil:
		n.Type, n.Val = graph.NodeLabel, "null"
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, json.Number:
		raw, err := json.Marshal(v)
		if err != nil {
			b.err = err
		}
		n.Type, n.Val = graph.NodeNum, string(raw)
	default:
		b.err = fmt.Errorf("unsupported argument %T, use Param, Bind, Object or List", v)
	}
	return n
}

func (b *builder) appendArgs(args []graph.Arg, extra []Argument) []graph.Arg {
	if len(args)+len(extra) > graph.MaxArguments {
		b.err = fmt.Errorf("too many arguments")
		return nil
	}
	for _, a := range extra {
		for _, prev := range args {
			if a.name == prev.Name {
				b.err = fmt.Errorf("duplicate argument %q", a.name)
				return nil
			}
		}
		args = append(args, graph.Arg{Name: b.name(a.name), Val: b.literal(a.value, 0, false)})
		if b.err != nil {
			break
		}
	}
	return args
}

func (b *builder) writeArgs(args []graph.Arg) {
	if len(args) == 0 {
		return
	}
	b.text.WriteByte('(')
	for i, a := range args {
		if i != 0 {
			b.text.WriteString(", ")
		}
		b.text.WriteString(a.Name + ": ")
		b.writeValue(a.Val)
	}
	b.text.WriteByte(')')
}

func (b *builder) directives(dirs []directive) []graph.Directive {
	var result []graph.Directive
	for _, d := range dirs {
		if b.err != nil {
			break
		}
		args := b.appendArgs(nil, d.args)
		b.text.WriteString(" @" + b.name(d.name))
		b.writeArgs(args)
		result = append(result, graph.Directive{Name: d.name, Args: args})
	}
	return result
}

func (b *builder) writeDefaults(defaults []Argument) {
	if len(defaults) == 0 {
		return
	}
	if len(defaults) > graph.MaxArguments {
		b.err = fmt.Errorf("too many variable defaults")
		return
	}
	b.text.WriteByte('(')
	for i, d := range defaults {
		if i > 0 {
			b.text.WriteString(", ")
		}
		for _, prev := range defaults[:i] {
			if d.name == prev.name {
				b.err = fmt.Errorf("duplicate default for %q", d.name)
				return
			}
		}
		name := b.variable(bind(Param(d.name))).Val
		n := b.literal(d.value, 0, true)
		if b.err != nil {
			return
		}
		b.op.VarDef = append(b.op.VarDef, graph.VarDef{Name: name, Val: n})
		b.text.WriteString("$" + name + " = ")
		b.writeValue(n)
	}
	b.text.WriteByte(')')
}

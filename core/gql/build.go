package gql

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/internal/graph"
)

type builder struct {
	op                  *graph.Operation
	text                *bytes.Buffer
	fragments           map[string]*compiledFragment
	depth, level, nodes int
	values              map[string]json.RawMessage
	err                 error
	predicates          int
	goal                bool
}

// Build returns a reusable document and its separate JSON variables. The
// document's String method renders the equivalent parameterized GraphQL.
func (q Query) Build(vars ...Vars) (core.Document, json.RawMessage, error) {
	doc, bound, err := q.build()
	if err != nil {
		return core.Document{}, nil, err
	}
	raw, err := variables(bound, vars)
	if err != nil {
		return core.Document{}, nil, err
	}
	return doc, raw, nil
}

func (q Query) build() (core.Document, map[string]json.RawMessage, error) {
	return q.buildOperation(false)
}

// Row mutations carry structured arguments in place of a JSON input variable.
func (q Query) buildOperation(rowMutation bool) (core.Document, map[string]json.RawMessage, error) {
	b := builder{op: graph.NewOperation(1 + len(q.fields) + len(q.children)), text: new(bytes.Buffer)}
	op := q.operation()
	q.op = nil
	switch {
	case op.subscription && q.action != "":
		return core.Document{}, nil, fmt.Errorf("subscriptions cannot perform mutations")
	case op.subscription:
		b.op.Type = graph.OpSub
		b.text.WriteString("subscription")
	case q.action != "" || rowMutation:
		b.op.Type = graph.OpMutate
		b.text.WriteString("mutation")
	default:
		b.op.Type = graph.OpQuery
		b.text.WriteString("query")
	}
	if op.name != "" {
		b.op.Name = b.name(op.name)
		b.text.WriteString(" " + op.name)
	}
	b.writeDefaults(op.defaults)
	b.op.Directives = b.directives(op.dirs)
	b.goal = slices.ContainsFunc(b.op.Directives, func(d graph.Directive) bool { return d.Name == "goal" })
	b.text.WriteString(" { ")
	b.selection(q, -1, false)
	ordered := false
	for _, directive := range b.op.Directives {
		ordered = ordered || directive.Name == "atomic" || directive.Name == "recover"
	}
	for _, root := range op.roots {
		if b.err != nil {
			break
		}
		if root.action != q.action && (!ordered || root.action == "" || q.action == "") {
			b.err = fmt.Errorf("roots must all be reads or use the same mutation action")
			break
		}
		b.text.WriteByte(' ')
		b.selection(root, -1, false)
	}
	if b.err != nil {
		return core.Document{}, nil, b.err
	}
	b.text.WriteString(" }")
	for _, fr := range b.op.Frags {
		b.text.WriteByte(' ')
		b.text.Write(fr.Value)
	}
	b.op.Query = b.text.Bytes()
	doc := graph.NewDocument(b.op)
	if slices.ContainsFunc(b.op.Directives, func(d graph.Directive) bool { return d.Name == "outcome" }) {
		if err := core.ValidateOutcomeDocument(doc, b.values); err != nil {
			return core.Document{}, nil, err
		}
	}
	if b.goal {
		if err := core.ValidateGoalDocument(doc, b.values); err != nil {
			return core.Document{}, nil, err
		}
	}
	return doc, b.values, nil
}

const variablePrefix = "_gjv"

func variables(bound map[string]json.RawMessage, vars []Vars) (json.RawMessage, error) {
	if len(vars) > 1 {
		return nil, fmt.Errorf("supply one variables map")
	}
	if len(vars) == 1 && len(vars[0]) != 0 {
		if len(bound) == 0 {
			return json.Marshal(vars[0])
		}
		all := make(Vars, len(bound)+len(vars[0]))
		for k, v := range bound {
			all[k] = v
		}
		for k, v := range vars[0] {
			if _, ok := bound[k]; ok {
				return nil, fmt.Errorf("variable %q is already bound", k)
			}
			all[k] = v
		}
		return json.Marshal(all)
	}
	if len(bound) == 0 {
		return nil, nil
	}
	return json.Marshal(bound)
}

func (b *builder) name(name string) string {
	if !graph.ValidName(name) && b.err == nil {
		b.err = fmt.Errorf("invalid GraphQL identifier %q", name)
	}
	return name
}

func (b *builder) variable(v operand) *graph.Node {
	if v.err != nil {
		b.err = v.err
		return &graph.Node{}
	}
	name := string(v.param)
	if name != "" {
		b.name(name)
		if strings.HasPrefix(name, variablePrefix) {
			b.err = fmt.Errorf("parameter prefix %q is reserved", variablePrefix)
		}
	} else {
		if b.values == nil {
			b.values = make(map[string]json.RawMessage)
		}
		name = variablePrefix + strconv.Itoa(len(b.values))
		b.values[name] = v.raw
	}
	return &graph.Node{Type: graph.NodeVar, Val: name}
}

func (b *builder) page(v operand) *graph.Node {
	if v.param != "" {
		return b.variable(v)
	}
	if _, err := strconv.ParseUint(string(v.raw), 10, 31); err != nil {
		b.err = fmt.Errorf("expected a nonnegative 32-bit integer for pagination")
	}
	return &graph.Node{Type: graph.NodeNum, Val: string(v.raw)}
}

func object(name string, children ...*graph.Node) *graph.Node {
	obj := &graph.Node{Type: graph.NodeObj, Name: name, Children: children, CMap: make(map[string]*graph.Node, len(children))}
	for _, child := range children {
		child.Parent = obj
		obj.CMap[child.Name] = child
	}
	return obj
}

func (b *builder) predicate(p Predicate) *graph.Node {
	b.predicates++
	if b.predicates > graph.MaxFields || b.err != nil {
		if b.err == nil {
			b.err = fmt.Errorf("too many predicates")
		}
		return &graph.Node{}
	}
	if p.op == "not" && len(p.group) == 1 {
		return object("not", b.predicate(p.group[0]))
	}
	if p.op == "related" {
		return object(b.name(p.column), b.predicate(Predicate{op: "and", group: p.group}))
	}
	if p.op == "and" || p.op == "or" {
		if len(p.group) == 0 {
			b.err = fmt.Errorf("empty %s predicate", p.op)
			return &graph.Node{}
		}
		if len(p.group) == 1 {
			return b.predicate(p.group[0])
		}
		list := &graph.Node{Type: graph.NodeList, Name: p.op}
		for _, term := range p.group {
			item := object("", b.predicate(term))
			item.Parent = list
			list.Children = append(list.Children, item)
			if b.err != nil {
				break
			}
		}
		return list
	}
	var value *graph.Node
	switch {
	case p.op == "is_null":
		if string(p.value.raw) != "true" && string(p.value.raw) != "false" {
			b.err = fmt.Errorf("is_null requires a boolean")
		}
		value = &graph.Node{Type: graph.NodeBool, Val: string(p.value.raw)}
	case (p.op == "eq" || p.op == "neq") && string(p.value.raw) == "null":
		value = &graph.Node{Type: graph.NodeLabel, Val: "null"}
	default:
		value = b.variable(p.value)
	}
	value.Name = b.name(p.op)
	return object(b.name(p.column), value)
}

func (b *builder) arguments(q Query) []graph.Arg {
	var args []graph.Arg
	if len(q.where) != 0 {
		where := b.predicate(Predicate{op: "and", group: q.where})
		args = append(args, graph.Arg{Name: "where", Val: object("", where)})
	}
	if len(q.require) != 0 {
		requirement := b.predicate(Predicate{op: "and", group: q.require})
		args = append(args, graph.Arg{Name: "require", Val: object("", requirement)})
	}
	if len(q.order) != 0 {
		cols := make([]*graph.Node, 0, len(q.order))
		for _, o := range q.order {
			cols = append(cols, &graph.Node{Type: graph.NodeLabel, Name: b.name(o.column), Val: o.direction})
		}
		args = append(args, graph.Arg{Name: "order_by", Val: object("", cols...)})
	}
	if q.limit != nil {
		args = append(args, graph.Arg{Name: "limit", Val: b.page(*q.limit)})
	}
	if q.offset != nil {
		args = append(args, graph.Arg{Name: "offset", Val: b.page(*q.offset)})
	}
	switch q.action {
	case "":
	case "delete", "restore":
		args = append(args, graph.Arg{Name: q.action, Val: &graph.Node{Type: graph.NodeBool, Val: "true"}})
	default:
		var input *graph.Node
		if q.bindings == nil {
			input = b.variable(q.input)
		} else {
			cols := make([]*graph.Node, 0, len(q.bindings))
			for _, col := range slices.Sorted(maps.Keys(q.bindings)) {
				v := b.variable(q.bindings[col])
				v.Name = b.name(col)
				cols = append(cols, v)
			}
			input = object("", cols...)
		}
		args = append(args, graph.Arg{Name: q.action, Val: input})
	}
	return b.appendArgs(args, q.args)
}

func (b *builder) addField(parent int32, f graph.Field) int32 {
	if len(b.op.Fields) >= graph.MaxFields {
		b.err = fmt.Errorf("too many fields (max %d)", graph.MaxFields)
		return -1
	}
	f.ID, f.ParentID = int32(len(b.op.Fields)), parent
	if parent >= 0 {
		p := &b.op.Fields[parent]
		p.Children = append(p.Children, f.ID)
	}
	b.op.Fields = append(b.op.Fields, f)
	return f.ID
}

func (b *builder) field(name, alias string, args []graph.Arg, dirs []directive) graph.Field {
	f := graph.Field{Name: b.name(name), Alias: alias, Args: args}
	if alias != "" {
		b.text.WriteString(b.name(alias) + ": ")
	}
	b.text.WriteString(f.Name)
	b.writeArgs(args)
	f.Directives = b.directives(dirs)
	return f
}

func (q Query) hasArguments() bool {
	return len(q.args)+len(q.where)+len(q.require)+len(q.order) != 0 || q.limit != nil || q.offset != nil
}

func (b *builder) selection(q Query, parent int32, member bool) {
	if b.err != nil {
		return
	}
	keyed := slices.ContainsFunc(q.args, func(arg Argument) bool { return arg.name == "id" })
	goal := parent == -1 && b.goal
	switch {
	case q.err != nil:
		b.err = q.err
	case q.op != nil:
		b.err = fmt.Errorf("operation options must be on the outermost query")
	case goal && (q.action != "" || !keyed || q.cursor || len(q.fields)+len(q.children)+len(q.members) != 0):
		b.err = fmt.Errorf("goal requires a row ID and no selection or mutation")
	case !goal && len(q.fields)+len(q.children)+len(q.members) == 0:
		b.err = fmt.Errorf("empty selection for %q", q.table)
	case len(q.members) > 0 && (len(q.fields)+len(q.children) > 0 || parent < 0):
		b.err = fmt.Errorf("On requires a polymorphic relationship with only inline fragments")
	case member && (q.alias != "" || q.hasArguments() || q.cursor):
		b.err = fmt.Errorf("inline fragments inherit the relationship's arguments")
	case parent != -1 && q.action != "":
		b.err = fmt.Errorf("nested selections cannot perform mutations")
	case q.action == "insert" && (len(q.where) != 0 || keyed):
		b.err = fmt.Errorf("insert does not accept a filter")
	case (q.action == "update" || q.action == "upsert" || q.action == "delete" || q.action == "restore" || q.action == "undo") && len(q.where) == 0 && !keyed:
		b.err = fmt.Errorf("%s requires a filter", q.action)
	case len(q.require) != 0 && q.action != "update" && q.action != "delete" && q.action != "restore":
		b.err = fmt.Errorf("require applies to an update, delete or restore")
	case q.cursor && q.action != "":
		b.err = fmt.Errorf("mutations cannot return a cursor")
	}
	if b.err != nil {
		return
	}
	dirs := q.dirs
	if q.schema != "" {
		dirs = append([]directive{{"schema", []Argument{Arg("name", q.schema)}}}, dirs...)
	}
	if member {
		b.text.WriteString("... on ")
	}
	f := b.field(q.table, q.alias, b.arguments(q), dirs)
	if member {
		f.Type, f.Args = graph.FieldMember, b.op.Fields[parent].Args
	} else if len(q.members) > 0 {
		f.Type = graph.FieldUnion
	}
	if b.err != nil {
		return
	}
	f.Children = make([]int32, 0, min(graph.MaxFields, len(q.fields)+len(q.children)+len(q.members)))
	id := b.addField(parent, f)
	if b.err != nil || goal {
		return
	}
	b.selectionSet(q, id)
	if q.cursor && b.err == nil {
		name := q.alias
		if name == "" {
			name = q.table
		}
		name += "_cursor"
		b.text.WriteString(" " + name)
		cursor := graph.Field{Name: name}
		if parent == -1 {
			cursor.Type = graph.FieldKeyword
		}
		b.addField(parent, cursor)
	}
}

func (b *builder) selectionSet(q Query, id int32) {
	b.text.WriteString(" { ")
	for _, field := range q.fields {
		switch {
		case field.err != nil:
			b.err = field.err
		case field.spread != nil:
			b.spread(field.spread, id)
		default:
			f := b.field(field.name, field.alias, b.appendArgs(nil, field.args), field.dirs)
			b.addField(id, f)
		}
		if b.err != nil {
			return
		}
		b.text.WriteByte(' ')
	}
	for _, child := range q.children {
		b.selection(child, id, false)
		if b.err != nil {
			return
		}
		b.text.WriteByte(' ')
	}
	for _, child := range q.members {
		b.selection(child, id, true)
		if b.err != nil {
			return
		}
		b.text.WriteByte(' ')
	}
	b.text.WriteByte('}')
}

type compiledFragment struct {
	def      *fragment
	fragment graph.Fragment
	depth    int
}

// Compile each immutable fragment once, including its bound values. A spread
// copies field IDs using the same expansion as the GraphQL parser.
func (b *builder) spread(def *fragment, parent int32) {
	name, q := b.name(def.name), def.body
	if b.err != nil {
		return
	}
	if b.fragments == nil {
		b.fragments = make(map[string]*compiledFragment)
	}
	entry := b.fragments[name]
	switch {
	case entry != nil && entry.def != def:
		b.err = fmt.Errorf("conflicting definitions of fragment %q", name)
		return
	case entry == nil:
		switch {
		case q.err != nil:
			b.err = q.err
		case strings.EqualFold(name, "on") || !graph.ValidName(q.table) || len(q.fields)+len(q.children) == 0:
			b.err = fmt.Errorf("invalid or empty fragment %q", name)
		case q.op != nil || q.action != "" || q.schema != "" || q.alias != "" || q.hasArguments() || len(q.dirs)+len(q.members) != 0 || q.cursor:
			b.err = fmt.Errorf("fragment %q requires a plain selection", name)
		case b.level >= graph.MaxFragmentDepth:
			b.err = fmt.Errorf("fragment nesting exceeds %d", graph.MaxFragmentDepth)
		}
		if b.err != nil {
			return
		}
		entry = &compiledFragment{def: def}
		b.fragments[name] = entry
		fields, text, depth := b.op.Fields, b.text, b.depth
		b.op.Fields, b.text, b.depth = nil, new(bytes.Buffer), 0
		b.text.WriteString("fragment " + name + " on " + q.table)
		b.level++
		b.selectionSet(q, -1)
		b.level--
		entry.depth = b.depth + 1
		entry.fragment = graph.Fragment{Name: name, On: strings.ToLower(q.table), Fields: b.op.Fields, Value: b.text.Bytes()}
		b.op.Fields, b.text, b.depth = fields, text, depth
		if b.err != nil {
			return
		}
		b.op.Frags = append(b.op.Frags, entry.fragment)
	}
	if entry.depth == 0 || entry.depth+b.level > graph.MaxFragmentDepth {
		b.err = fmt.Errorf("invalid fragment dependency depth for %q", name)
		return
	}
	b.depth = max(b.depth, entry.depth)
	b.text.WriteString("..." + name)
	b.op.Fields, b.err = graph.AppendFragment(b.op.Fields, parent, entry.fragment)
}

// Only names, structural literals and variable references are rendered.
func (b *builder) writeValue(node *graph.Node) {
	switch node.Type {
	case graph.NodeObj, graph.NodeList:
		open, close := byte('{'), byte('}')
		if node.Type == graph.NodeList {
			open, close = '[', ']'
		}
		b.text.WriteByte(open)
		for i, child := range node.Children {
			if i != 0 {
				b.text.WriteString(", ")
			}
			if child.Name != "" {
				b.text.WriteString(child.Name + ": ")
			}
			b.writeValue(child)
		}
		b.text.WriteByte(close)
	case graph.NodeStr:
		raw, _ := json.Marshal(node.Val)
		b.text.Write(raw)
	case graph.NodeVar:
		b.text.WriteString("$" + node.Val)
	default:
		b.text.WriteString(node.Val)
	}
}

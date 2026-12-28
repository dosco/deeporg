package graph

// TableInfo is a detached view of the selectable logical columns, before
// dialect storage overrides. It never exposes the mutable parser tree.
type TableInfo struct {
	Name, Schema string
	Columns      []ColumnInfo
}

type ColumnInfo struct {
	Name, Type string
	List       bool
}

func (t Type) Selectable() TableInfo {
	info := TableInfo{Name: t.Name}
	for _, d := range t.Directives {
		switch d.Name {
		case "blocked", "function":
			return info
		case "schema":
			for _, arg := range d.Args {
				if arg.Name == "name" {
					info.Schema = arg.Val.Val
				}
			}
		}
	}
fields:
	for _, f := range t.Fields {
		for _, d := range f.Directives {
			if d.Name == "blocked" {
				continue fields
			}
		}
		info.Columns = append(info.Columns, ColumnInfo{Name: f.Name, Type: f.Type, List: f.List})
	}
	return info
}

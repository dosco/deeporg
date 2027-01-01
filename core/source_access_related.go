package core

import (
	"fmt"
	"sort"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/sdata"
)

// A role's row filter on one table carries over to the tables that point at
// it through a foreign key. When a role reads only the enterprise accounts,
// it reads only the invoices of those accounts, and only the payments of
// those invoices. Without this a person reads every invoice, and the
// invoices of the accounts hidden from them come back with no account, which
// tells them those accounts exist and what they paid.
//
// The carried filter is GraphJin's own related-table filter, added to the
// table's role filters, so it holds in every query the engine compiles for
// the role: lists, totals, nested selections and the agent's queries alike.
//
// The rules, kept simple so an admin can predict them:
//   - Only a row filter carries over. A table hidden from the role, or one the
//     role reads in full, limits nothing that points at it.
//   - A table that points at several limited tables is limited by all of
//     them: an invoice shows only when its account and its subscription both
//     show.
//   - A table that points at the same limited table through several columns
//     shows a row when any of them reaches a row the role sees: a ticket
//     opened by or assigned to the person.
//   - A row whose foreign key is empty does not point at a row the role sees,
//     so it is hidden.
//   - A carried filter follows foreign keys up to relatedLimitHops tables
//     away, and never back through a table already on the way.
//   - A grant with ignore_related_limits takes no carried filter, and so
//     passes none on.

// relatedLimitHops is how many foreign keys a row filter is followed through.
const relatedLimitHops = 3

// relatedLink is one foreign key from a table to another table of the same
// database.
type relatedLink struct {
	// key names the relationship in a where filter. It is "" when no key
	// names this foreign key alone.
	key    string
	column string
	target int
}

// relatedLinks lists the foreign keys of each table that point at another
// table of the same database, by the table's index in dbinfo.Tables.
func relatedLinks(dbinfo *sdata.DBInfo) [][]relatedLink {
	index := make(map[string]int, len(dbinfo.Tables))
	for i := range dbinfo.Tables {
		t := &dbinfo.Tables[i]
		index[strings.ToLower(t.Schema+"."+t.Name)] = i
	}
	// Every column of a composite foreign key after the first is covered by
	// the first one's relationship.
	laterComposite := map[string]bool{}
	for _, cfk := range dbinfo.CompositeFKs {
		for i, col := range cfk.LocalCols {
			if i > 0 {
				laterComposite[strings.ToLower(cfk.Schema+"."+cfk.Table+"."+col)] = true
			}
		}
	}
	out := make([][]relatedLink, len(dbinfo.Tables))
	for i := range dbinfo.Tables {
		t := &dbinfo.Tables[i]
		for _, col := range t.Columns {
			if col.FKeyTable == "" || col.FKeyCol == "" || col.FKeyDatabase != "" || col.FKRecursive {
				continue
			}
			if laterComposite[strings.ToLower(t.Schema+"."+t.Name+"."+col.Name)] {
				continue
			}
			schema := col.FKeySchema
			if schema == "" {
				schema = t.Schema
			}
			target, ok := index[strings.ToLower(schema+"."+col.FKeyTable)]
			if !ok || target == i {
				continue
			}
			out[i] = append(out[i], relatedLink{
				key:    relatedLinkKey(t, col, &dbinfo.Tables[target]),
				column: col.Name,
				target: target,
			})
		}
		// Databases list columns in different orders; the filter reads the
		// same on each.
		sort.SliceStable(out[i], func(a, b int) bool { return out[i][a].column < out[i][b].column })
	}
	return out
}

// relatedLinkKey is the name a where filter on t uses for the table col
// points at. The schema graph files each foreign key under the column's name
// without its _id ending (account_id is account), and, when the column is the
// only one pointing at that table, under the table's own name too. A name
// that is also a column of t reads as that column, so it cannot be used.
func relatedLinkKey(t *sdata.DBTable, col sdata.DBColumn, target *sdata.DBTable) string {
	usable := func(name string) bool {
		return name != "" && !strings.EqualFold(name, t.Name) && !tableHasColumn(t, name)
	}
	if rel := sdata.GetRelName(col.Name); rel != col.Name && usable(rel) {
		return rel
	}
	n := 0
	for _, c := range t.Columns {
		if c.FKeyTable == col.FKeyTable && c.FKeySchema == col.FKeySchema && c.FKeyDatabase == "" {
			n++
		}
	}
	if n == 1 && usable(target.Name) {
		return target.Name
	}
	return ""
}

// relatedLimiter works out the filters a role's row filters carry to the
// tables that point at them. Each slice is indexed like dbinfo.Tables.
type relatedLimiter struct {
	links [][]relatedLink
	// own is the role's row filter on a table, "" when it has none.
	own []string
	// readable is whether the role may read a table at all.
	readable []bool
	// ignore is whether the role's grant for a table opts out.
	ignore []bool
}

// carried returns the filter table i takes from the tables it points at, ""
// when it takes none. ok is false when a table it points at is limited and
// no where filter can name the foreign key; the table must then be closed to
// the role rather than shown in full.
func (l *relatedLimiter) carried(i int) (filter string, ok bool) {
	return l.carriedFrom(i, 0, []int{i}, nil)
}

func (l *relatedLimiter) carriedFrom(i, depth int, chain []int, origins *[]int) (string, bool) {
	if l.ignore[i] || depth >= relatedLimitHops {
		return "", true
	}
	var parts []string
	done := map[int]bool{}
	for _, link := range l.links[i] {
		u := link.target
		if done[u] || inChain(chain, u) || !l.readable[u] {
			continue
		}
		done[u] = true
		sub, ok := l.limitOf(u, depth+1, append(chain[:len(chain):len(chain)], u))
		if !ok {
			if origins != nil {
				*origins = append(*origins, u)
			}
			return "", false
		}
		if sub == "" {
			continue
		}
		if origins != nil {
			*origins = append(*origins, u)
		}
		// Every foreign key from i to u: a row shows when any of them
		// reaches a row of u the role sees.
		var ors []string
		for _, other := range l.links[i] {
			if other.target != u {
				continue
			}
			if other.key == "" {
				return "", false
			}
			ors = append(ors, fmt.Sprintf("{ %s: %s }", other.key, sub))
		}
		parts = append(parts, joinFilters("or", ors))
	}
	return joinFilters("and", parts), true
}

// limitOf is everything that limits the role's rows of table u: its own row
// filter and what it carries from further along.
func (l *relatedLimiter) limitOf(u, depth int, chain []int) (string, bool) {
	var parts []string
	if own := strings.TrimSpace(l.own[u]); strings.HasPrefix(own, "{") {
		parts = append(parts, own)
	}
	carried, ok := l.carriedFrom(u, depth, chain, nil)
	if !ok {
		return "", false
	}
	if carried != "" {
		parts = append(parts, carried)
	}
	return joinFilters("and", parts), true
}

func joinFilters(op string, parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	default:
		return fmt.Sprintf("{ %s: [%s] }", op, strings.Join(parts, ", "))
	}
}

func inChain(chain []int, i int) bool {
	for _, c := range chain {
		if c == i {
			return true
		}
	}
	return false
}

// carryRowFilters adds to a role's table rules the filters its row filters
// carry to the tables that point at them.
func (gj *graphjinEngine) carryRowFilters(source, role string, dbinfo *sdata.DBInfo, links [][]relatedLink, ruled []bool, rules []RoleTable, grants []*sourceGrantEntry, limits *[]RelatedAccessLimit) {
	n := len(rules)
	l := &relatedLimiter{
		links:    links,
		own:      make([]string, n),
		readable: make([]bool, n),
		ignore:   make([]bool, n),
	}
	limited := false
	for i := range rules {
		if !ruled[i] || rules[i].Query == nil || rules[i].Query.Block {
			continue
		}
		l.readable[i] = true
		if g := grants[i]; g != nil {
			l.own[i] = strings.TrimSpace(g.table.Filter)
			l.ignore[i] = g.table.IgnoreRelatedLimits
			if l.own[i] != "" {
				limited = true
			}
		}
	}
	if !limited {
		return
	}
	var names []string
	if limits != nil {
		names = relatedAccessNames(dbinfo)
	}
	for i := range rules {
		if !l.readable[i] {
			continue
		}
		var filter string
		var ok bool
		if limits == nil {
			filter, ok = l.carried(i)
		} else {
			var origins []int
			filter, ok = l.carriedFrom(i, 0, []int{i}, &origins)
			overridden := false
			for _, configured := range gj.conf.Roles {
				if strings.EqualFold(configured.Name, role) && roleTableExistsCore(configured, dbinfo.Tables[i].Name, dbinfo.Tables[i].Schema, source) {
					overridden = true
					break
				}
			}
			if len(origins) != 0 && !overridden {
				from := make([]string, 0, len(origins))
				for _, origin := range origins {
					from = append(from, names[origin])
				}
				sort.Strings(from)
				*limits = append(*limits, RelatedAccessLimit{source, names[i], from, !ok})
			}
		}
		if !ok {
			// A limited table this one points at cannot be named in a
			// filter, so the limit cannot be carried. Closing the table is
			// the safe answer; showing it in full would show the rows the
			// rule hides.
			rules[i].Query = &Query{Block: true}
			if gj.log != nil {
				gj.log.Printf("sources[%q].access.grants: role %q: table %q points at a table the role reads only some rows of, through a foreign key no filter can name, so the table is closed to the role; give it ignore_related_limits to open it", source, role, dbinfo.Tables[i].Name)
			}
			continue
		}
		if filter == "" {
			continue
		}
		q := *rules[i].Query
		q.Filters = append(append([]string(nil), q.Filters...), filter)
		rules[i].Query = &q
	}
}

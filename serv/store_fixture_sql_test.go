package serv

import (
	"strconv"
	"strings"
)

// SQL fixture helpers for injecting legacy schemas, triggers and broken state.
// q expands {t} to the table name and rebinds ? placeholders for postgres.
func (st *sqlAuthStore) q(query string) string {
	query = strings.ReplaceAll(query, "{t}", artifactTableName(st.dbType, st.schema, authStoreTable))
	if st.dbType != "postgres" && st.dbType != "" {
		return query
	}
	var b strings.Builder
	n := 0
	for _, c := range query {
		if c == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteRune(c)
	}
	return b.String()
}

func (d *workspaceDirectory) bind(query string) string {

	names := []string{"{users}", d.table(workspaceUsers), "{accounts}", d.table(workspaceAccounts),
		"{members}", d.table(workspaceMembers)}
	for _, table := range workspaceAccessTables {
		names = append(names, "{"+table.key+"}", d.table(table.name))
	}
	binder := strings.NewReplacer(names...)
	return (&sqlAuthStore{dbType: d.dbType}).q(binder.Replace(query))
}

func (j *chatJournal) table(name string) string {
	return artifactTableName(j.st.dbType, j.st.schema, name)
}

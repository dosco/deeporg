package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

var anchor = []ddl.TableBuilder{
	ddl.Table("graphjin_system_anchor").
		Column("id", ddl.Text().PrimaryKey()),
}

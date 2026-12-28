package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

var receipt = []ddl.TableBuilder{
	ddl.Table("chat_receipts").
		Column("id", ddl.Varchar(64).PrimaryKey()).
		Column("proof", ddl.Varchar(64).NotNull()).
		Column("created_at", ddl.Varchar(40).NotNull()),
}

package serv

import (
	"context"
	"database/sql"
)

// InitAdmin initializes the legacy admin schema before engine startup.
func InitAdmin(db *sql.DB, dbtype string) error {
	ctx := context.Background()
	if err := migrateStore(ctx, db, dbtype, defaultStoreSchema, "admin"); err != nil {
		return err
	}
	_, err := storeGraphQL(dbtype, defaultStoreSchema, `mutation { params(insert:{key:"admin.version", value:"1"}, on_conflict:{columns:[key],action:ignore}) { affected_rows } }`).Exec(ctx, db)
	return err
}

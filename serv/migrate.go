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
	_, err := storeStatement(dbtype, defaultStoreSchema, adminVersionInsert).Exec(ctx, db, "admin.version", "1")
	return err
}

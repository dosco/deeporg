package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/serv/v4"
)

// outputSQL prints the operations as SQL statements
func outputSQL(ops []core.SchemaOperation, showDestructive bool) {
	for _, op := range ops {
		if op.Danger && !showDestructive {
			continue
		}

		prefix := ""
		if op.Danger {
			prefix = "-- DESTRUCTIVE: "
		}

		switch op.Type {
		case "create_table":
			fmt.Printf("%s-- Create table: %s\n", prefix, op.Table)
		case "add_column":
			fmt.Printf("%s-- Add column: %s.%s\n", prefix, op.Table, op.Column)
		case "drop_table":
			fmt.Printf("%s-- Drop table: %s\n", prefix, op.Table)
		case "drop_column":
			fmt.Printf("%s-- Drop column: %s.%s\n", prefix, op.Table, op.Column)
		case "add_index":
			fmt.Printf("%s-- Add index on: %s.%s\n", prefix, op.Table, op.Column)
		case "add_constraint":
			fmt.Printf("%s-- Add constraint on: %s.%s\n", prefix, op.Table, op.Column)
		}

		fmt.Println(op.SQL)
		fmt.Println()
	}
}

// outputJSON prints the operations as JSON
func outputJSON(ops []core.SchemaOperation) {
	type jsonOp struct {
		Type        string `json:"type"`
		Table       string `json:"table"`
		Column      string `json:"column,omitempty"`
		SQL         string `json:"sql"`
		Destructive bool   `json:"destructive,omitempty"`
	}

	var jsonOps []jsonOp
	for _, op := range ops {
		jsonOps = append(jsonOps, jsonOp{
			Type:        op.Type,
			Table:       op.Table,
			Column:      op.Column,
			SQL:         op.SQL,
			Destructive: op.Danger,
		})
	}

	output, err := json.MarshalIndent(jsonOps, "", "  ")
	if err != nil {
		log.Fatalf("Failed to marshal JSON: %s", err)
	}
	fmt.Println(string(output))
}

func applySQLChanges(ctx context.Context, conn *sql.DB, dbType, dbName string, sqls []string) error {
	if !schemaDDLUsesTransaction(dbType) {
		for _, sql := range sqls {
			if _, err := conn.ExecContext(ctx, sql); err != nil {
				return fmt.Errorf("failed to execute SQL: %s\nError: %w", sql, err)
			}
		}
		return nil
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		if dbName != "" {
			return fmt.Errorf("failed to begin transaction for %s: %w", dbName, err)
		}
		return fmt.Errorf("failed to begin transaction: %w", err)
	}

	for _, sql := range sqls {
		if _, err := tx.ExecContext(ctx, sql); err != nil {
			if rbErr := tx.Rollback(); rbErr != nil {
				log.Warnf("Rollback failed: %s", rbErr)
			}
			return fmt.Errorf("failed to execute SQL: %s\nError: %w", sql, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

func schemaDDLUsesTransaction(dbType string) bool {
	return strings.ToLower(strings.TrimSpace(dbType)) != "cassandra"
}

// isMultiDBMode checks if multi-database mode is configured
func isMultiDBMode() bool {
	return len(conf.Resolved.Databases) > 0
}

// openMultiDBConnections opens connections to all configured databases
func openMultiDBConnections() (map[string]*sql.DB, error) {
	connections := make(map[string]*sql.DB)

	for name, dbConf := range conf.Resolved.Databases {
		if !core.SupportsSchemaDDL(dbConf.Type) {
			log.Debugf("Skipping database %q for schema DDL: type %q is not supported", name, dbConf.Type)
			continue
		}

		// Create a temporary config for this database
		tempConf := &serv.Config{}
		*tempConf = *conf
		tempConf.DB = serv.Database{
			Type:       dbConf.Type,
			Host:       dbConf.Host,
			Port:       uint16(dbConf.Port),
			User:       dbConf.User,
			Password:   dbConf.Password,
			DBName:     dbConf.DBName,
			ConnString: dbConf.ConnString,
		}

		conn, err := serv.NewDB(tempConf, true, log)
		if err != nil {
			// Close any already opened connections
			for _, c := range connections {
				c.Close() //nolint:errcheck
			}
			return nil, fmt.Errorf("failed to connect to database '%s': %w", name, err)
		}
		connections[name] = conn
	}

	return connections, nil
}

// computeSchemaDiffMulti computes schema diff for all databases in multi-DB mode
func computeSchemaDiffMulti(destructive bool) (map[string][]core.SchemaOperation, error) {
	files, err := sourceSchemaDDLFiles()
	if err != nil {
		return nil, fmt.Errorf("failed to read source DDL files: %w", err)
	}
	if err := ensureNoSchemaDDLAmbiguity(files); err != nil {
		return nil, err
	}

	// Open connections to all databases
	connections, err := openMultiDBConnections()
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, conn := range connections {
			conn.Close() //nolint:errcheck
		}
	}()

	// Build dbTypes map from config
	dbTypes := make(map[string]string)
	for name, dbConf := range conf.Resolved.Databases {
		dbTypes[name] = dbConf.Type
	}

	// Compute diff using core package
	opts := core.DiffOptions{
		Destructive: destructive,
	}

	if len(files) != 0 {
		results := make(map[string][]core.SchemaOperation)
		for _, file := range files {
			dbType := dbTypes[file.Source]
			if !core.SupportsSchemaDDL(dbType) {
				return nil, fmt.Errorf("schema DDL is not supported for source %q with database type %q", file.Source, dbType)
			}
			conn, ok := connections[file.Source]
			if !ok {
				return nil, fmt.Errorf("%s has no configured database source %q", file.Path, file.Source)
			}
			ops, err := core.SchemaDiff(conn, dbType, file.Data, conf.Blocklist, opts)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", file.Path, err)
			}
			if len(ops) != 0 {
				results[file.Source] = ops
			}
		}
		return results, nil
	}

	schemaBytes, schemaPath, err := readProjectSchemaDDL()
	if err != nil {
		return nil, fmt.Errorf("failed to read DeepORG DDL: %w", err)
	}
	log.Debugf("Using combined schema DDL: %s", schemaPath)
	return core.SchemaDiffMultiDB(connections, dbTypes, schemaBytes, conf.Blocklist, opts)
}

// outputSQLMulti prints the operations for all databases as SQL statements
func outputSQLMulti(results map[string][]core.SchemaOperation, showDestructive bool) {
	for dbName, ops := range results {
		if len(ops) == 0 {
			continue
		}

		fmt.Printf("-- Database: %s\n", dbName)
		fmt.Println("-- " + strings.Repeat("-", 40))
		outputSQL(ops, showDestructive)
		fmt.Println()
	}
}

// outputJSONMulti prints the operations for all databases as JSON
func outputJSONMulti(results map[string][]core.SchemaOperation) {
	type jsonOp struct {
		Database    string `json:"database"`
		Type        string `json:"type"`
		Table       string `json:"table"`
		Column      string `json:"column,omitempty"`
		SQL         string `json:"sql"`
		Destructive bool   `json:"destructive,omitempty"`
	}

	var jsonOps []jsonOp
	for dbName, ops := range results {
		for _, op := range ops {
			jsonOps = append(jsonOps, jsonOp{
				Database:    dbName,
				Type:        op.Type,
				Table:       op.Table,
				Column:      op.Column,
				SQL:         op.SQL,
				Destructive: op.Danger,
			})
		}
	}

	output, err := json.MarshalIndent(jsonOps, "", "  ")
	if err != nil {
		log.Fatalf("Failed to marshal JSON: %s", err)
	}
	fmt.Println(string(output))
}

// applyChangesMulti applies schema changes to all databases
func applyChangesMulti(results map[string][]core.SchemaOperation) error {
	// Open connections to all databases
	connections, err := openMultiDBConnections()
	if err != nil {
		return err
	}
	defer func() {
		for _, conn := range connections {
			conn.Close() //nolint:errcheck
		}
	}()

	ctx := context.Background()
	totalChanges := 0

	for dbName, ops := range results {
		if len(ops) == 0 {
			continue
		}

		sqls := core.GenerateDiffSQL(ops)
		conn := connections[dbName]

		dbType := conf.Resolved.Databases[dbName].Type
		if err := applySQLChanges(ctx, conn, dbType, dbName, sqls); err != nil {
			return fmt.Errorf("failed to apply schema to %s: %w", dbName, err)
		}
		log.Infof("[%s] Schema changes applied (%d changes)", dbName, len(ops))
		totalChanges += len(ops)
	}

	log.Infof("Total schema changes applied: %d", totalChanges)
	return nil
}

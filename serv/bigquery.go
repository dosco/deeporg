package serv

import (
	"context"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/bigquerydriver"
)

// initBigQuery opens a BigQuery dataset through the bigquerydriver connector.
//
// BigQuery has no host, port or password. The source is a project and a
// dataset, named in connection_string, and credentials are Application Default
// Credentials unless the source supplies a service account.
func initBigQuery(conf *Config, openDB, useTelemetry bool) (*dbConf, error) {
	connString := strings.TrimSpace(conf.DB.ConnString)
	if connString == "" {
		return nil, fmt.Errorf("bigquery requires connection_string: %sproject/dataset", bigquerydriver.Scheme)
	}
	bc, err := bigquerydriver.ParseDSN(connString)
	if err != nil {
		return nil, err
	}

	bc.CredentialsJSON = []byte(conf.DB.CredentialsJSON)

	// The connector keeps this context to refresh credentials, so it must not
	// be one that ends.
	connector, err := bigquerydriver.NewConnector(context.Background(), bc)
	if err != nil {
		return nil, err
	}
	return &dbConf{driverName: "bigquery", connector: connector}, nil
}

package serv

import (
	"encoding/json"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// No token is requested until the first query runs.
func testServiceAccountKey(t *testing.T) string {
	t.Helper()
	key, err := json.Marshal(map[string]string{
		"type":           "service_account",
		"project_id":     "acme-prod",
		"private_key_id": "test",
		"private_key":    string(generateTestRSAKeyPEM(t)),
		"client_email":   "graphjin@acme-prod.iam.gserviceaccount.com",
		"client_id":      "1",
		"token_uri":      "https://oauth2.googleapis.com/token",
	})
	require.NoError(t, err)
	return string(key)
}

func TestInitDBDriver_BigQuery(t *testing.T) {
	key := testServiceAccountKey(t)
	connString := "bigquery://acme-prod/analytics?location=EU"

	t.Run("type bigquery", func(t *testing.T) {
		conf := &Config{Serv: Serv{DB: Database{Type: "bigquery", ConnString: connString, CredentialsJSON: key}}}
		dc, err := initDBDriver(conf, true, false)
		require.NoError(t, err)
		assert.Equal(t, "bigquery", conf.Resolved.DBType)
		assert.Equal(t, "bigquery", dc.driverName)
		assert.NotNil(t, dc.connector, "bigquery opens through a connector, not a driver name")
	})

	t.Run("type left out", func(t *testing.T) {
		conf := &Config{Serv: Serv{DB: Database{ConnString: connString, CredentialsJSON: key}}}
		dc, err := initDBDriver(conf, true, false)
		require.NoError(t, err)
		assert.Equal(t, "bigquery", conf.Resolved.DBType, "a bigquery:// connection string names the type")
		assert.NotNil(t, dc.connector)
	})

	t.Run("resolved database source", func(t *testing.T) {
		conf := configuredDatabaseServiceConfig("bigquery", core.DatabaseConfig{Type: "bigquery", ConnString: connString, CredentialsJSON: key})
		dc, err := initDBDriver(conf, false, false)
		require.NoError(t, err)
		assert.Equal(t, "bigquery", conf.Resolved.DBType)
		assert.NotNil(t, dc.connector)
	})

}

func TestInitDBDriver_BigQueryConfigErrors(t *testing.T) {
	cases := []struct {
		name string
		db   Database
		want string
	}{
		{
			name: "no connection string",
			db:   Database{Type: "bigquery", Host: "bigquery.googleapis.com", DBName: "analytics"},
			want: "bigquery requires connection_string: bigquery://project/dataset",
		},
		{
			name: "no dataset",
			db:   Database{Type: "bigquery", ConnString: "bigquery://acme-prod"},
			want: "dataset id is required",
		},
		{
			name: "misspelled option",
			db:   Database{Type: "bigquery", ConnString: "bigquery://acme-prod/analytics?locaton=EU"},
			want: `unknown connection string option "locaton"`,
		},
		{
			name: "reject relative key file",
			db:   Database{Type: "bigquery", ConnString: "bigquery://acme-prod/analytics?credentials_file=absent.json"},
			want: `unknown connection string option "credentials_file"`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := initDBDriver(&Config{Serv: Serv{DB: c.db}}, true, false)
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
		})
	}
}

func TestDiscoverySampleSQL_BigQueryUsesBackticks(t *testing.T) {
	schema := &core.TableSchema{Schema: "analytics", Name: "orders"}
	ref := qualifiedTable("bigquery", schema)
	assert.Equal(t, "`analytics`.`orders`", ref)
	assert.Equal(t,
		"SELECT `id`, `placed at` FROM `analytics`.`orders` LIMIT 5",
		buildSampleQuery("bigquery", quoteIdent("bigquery", "id")+", "+quoteIdent("bigquery", "placed at"), ref, 5))
	// Other engines keep the standard double quotes.
	assert.Equal(t, `"analytics"."orders"`, qualifiedTable("postgres", schema))
}

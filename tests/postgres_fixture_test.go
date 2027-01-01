package tests_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/lib/pq"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

const (
	postgresImage        = "postgis/postgis:12-3.3"
	postgresFixtureLabel = "graphjin.fixture"
)

var reusePostgres = flag.Bool("reuse-postgres", false, "keep a local PostgreSQL container and clone fresh databases for this run")

func postgresFixtureOptions() ([]testcontainers.ContainerCustomizer, string, error) {
	opts := []testcontainers.ContainerCustomizer{
		postgres.WithUsername("tester"),
		postgres.WithDatabase("geo"),
		postgres.BasicWaitStrategies(),
	}
	var name string
	if *reusePostgres {
		seed, err := os.ReadFile("postgres.sql")
		if err != nil {
			return nil, "", err
		}
		// No test should connect to a template, even during another run.
		script := string(seed) + `
\connect postgres
ALTER DATABASE db ALLOW_CONNECTIONS false;
ALTER DATABASE geo ALLOW_CONNECTIONS false;
`
		digest := sha256.Sum256([]byte(postgresImage + "\n" + script))
		name = fmt.Sprintf("graphjin-pg-%x", digest[:8])
		opts = append(opts,
			postgres.WithPassword(rand.Text()),
			testcontainers.WithReuseByName(name),
			testcontainers.WithLabels(map[string]string{postgresFixtureLabel: name}),
			testcontainers.WithFiles(testcontainers.ContainerFile{
				Reader:            strings.NewReader(script),
				ContainerFilePath: "/docker-entrypoint-initdb.d/postgres.sql",
				FileMode:          0o644,
			}),
			testcontainers.CustomizeRequestOption(func(req *testcontainers.GenericContainerRequest) error {
				req.ExposedPorts = []string{"127.0.0.1::5432/tcp"}
				return nil
			}),
			testcontainers.WithConfigModifier(func(c *container.Config) {
				// WithReuseByName still registers the container for cleanup
				// when the creating process exits. Exempt only this fixture.
				delete(c.Labels, "org.testcontainers.reap")
			}),
			testcontainers.WithHostConfigModifier(func(h *container.HostConfig) { h.AutoRemove = true }),
		)
	} else {
		opts = append(opts, postgres.WithPassword("tester"), postgres.WithInitScripts("./postgres.sql"))
	}
	return opts, name, nil
}

func startPostgres(ctx context.Context) (func(context.Context) error, string, error) {
	opts, name, err := postgresFixtureOptions()
	if err != nil {
		return nil, "", err
	}
	pg, err := postgres.Run(ctx, postgresImage, opts...)
	if err != nil {
		return nil, "", err
	}
	// The single-use path owns the container. A reusable run only owns
	// the databases it successfully creates.
	app, geo := "db", "geo"
	cleanup := terminateFn(pg)
	if name != "" {
		info, err := pg.Inspect(ctx)
		if err != nil {
			return nil, "", err
		}
		if info.Config.Labels[postgresFixtureLabel] != name || info.Config.Image != postgresImage {
			return nil, "", fmt.Errorf("unexpected PostgreSQL container %s", name)
		}
		cleanup = func(context.Context) error { return nil }
	}
	conn, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return nil, "", errors.Join(err, cleanup(ctx))
	}
	u, err := url.Parse(conn)
	if err != nil {
		return nil, "", errors.Join(err, cleanup(ctx))
	}
	if name != "" {
		u.Path = "/postgres"
		app, geo, cleanup, err = clonePostgres(ctx, u.String())
		if err != nil {
			return nil, "", err
		}
		if testing.Verbose() {
			fmt.Fprintf(os.Stderr, "PostgreSQL container %s, private databases %s and %s\n", name, app, geo)
		}
	}
	u.Path = "/" + geo
	geoDB, err = sql.Open("postgres", u.String())
	if err != nil {
		return nil, "", errors.Join(err, cleanup(ctx))
	}
	u.Path = "/" + app
	return func(ctx context.Context) error {
		err := geoDB.Close()
		geoDB = nil
		if db != nil {
			err = errors.Join(err, db.Close())
		}
		return errors.Join(err, cleanup(ctx))
	}, u.String(), nil
}

// Each process owns its two clones, even when several suites overlap.
// PostgreSQL requires CREATE/DROP DATABASE outside a transaction.
func clonePostgres(ctx context.Context, conn string) (string, string, func(context.Context) error, error) {
	admin, err := sql.Open("postgres", conn)
	if err != nil {
		return "", "", nil, err
	}
	var created []string
	cleanup := func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		var errs []error
		for _, name := range created {
			_, err := admin.ExecContext(ctx, "DROP DATABASE "+pq.QuoteIdentifier(name))
			errs = append(errs, err)
		}
		return errors.Join(append(errs, admin.Close())...)
	}
	suffix := strings.ToLower(rand.Text())
	for _, template := range []string{"db", "geo"} {
		name := "gj_" + template + "_" + suffix
		_, err := admin.ExecContext(ctx, "CREATE DATABASE "+pq.QuoteIdentifier(name)+" TEMPLATE "+pq.QuoteIdentifier(template))
		if err != nil {
			return "", "", nil, errors.Join(fmt.Errorf("clone %s: %w", template, err), cleanup(ctx))
		}
		created = append(created, name)
	}
	return created[0], created[1], cleanup, nil
}

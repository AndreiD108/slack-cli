//go:build integration

// Package pgtest runs one pgvector Postgres container per test binary and
// hands each test a fresh database in it.
package pgtest

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// Image is the Postgres image with pgvector the tests run against.
const Image = "pgvector/pgvector:pg16"

var server struct {
	once      sync.Once
	container *postgres.PostgresContainer
	base      string
	err       error
	mu        sync.Mutex
	next      int
}

// Main runs the package's tests, then stops the container. Call it from
// TestMain: Ryuk is off under rootless podman, so nothing else stops it.
func Main(m *testing.M) {
	code := m.Run()
	if server.container != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		_ = server.container.Terminate(ctx)
		cancel()
	}
	os.Exit(code)
}

// DSN creates an empty database and returns its DSN.
func DSN(t testing.TB) string {
	t.Helper()
	base := start(t)
	server.mu.Lock()
	server.next++
	name := fmt.Sprintf("t%d", server.next)
	server.mu.Unlock()
	conn, err := pgx.Connect(t.Context(), base)
	if err != nil {
		t.Fatalf("connect to the test Postgres: %v", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(t.Context(), "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create test database: %v", err)
	}
	return withDatabase(t, base, name)
}

// MissingDSN returns the DSN of a database that does not exist.
func MissingDSN(t testing.TB) string {
	t.Helper()
	return withDatabase(t, start(t), "absent")
}

func withDatabase(t testing.TB, dsn, name string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse test DSN: %v", err)
	}
	u.Path = "/" + name
	return u.String()
}

func start(t testing.TB) string {
	t.Helper()
	server.once.Do(func() {
		if err := runtimeEnv(); err != nil {
			server.err = err
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		c, err := postgres.Run(ctx, Image,
			postgres.WithDatabase("pgtest"), postgres.WithUsername("test"), postgres.WithPassword("test"),
			testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).WithStartupTimeout(60*time.Second)))
		if err != nil {
			server.err = fmt.Errorf("start %s: %w", Image, err)
			return
		}
		server.container = c
		server.base, server.err = c.ConnectionString(ctx, "sslmode=disable")
	})
	if server.err != nil {
		t.Fatalf("pgvector container: %v", server.err)
	}
	return server.base
}

// runtimeEnv points testcontainers at rootless podman when DOCKER_HOST is
// unset, with Ryuk off (it cannot run there).
func runtimeEnv() error {
	if os.Getenv("DOCKER_HOST") != "" {
		return nil
	}
	if _, err := os.Stat("/var/run/docker.sock"); err == nil {
		return nil
	}
	sock := fmt.Sprintf("/run/user/%d/podman/podman.sock", os.Getuid())
	if _, err := os.Stat(sock); err != nil {
		return fmt.Errorf("no container runtime: start podman with `systemctl --user start podman.socket`, "+
			"or set DOCKER_HOST (%s: %w)", sock, err)
	}
	if err := os.Setenv("DOCKER_HOST", "unix://"+sock); err != nil {
		return err
	}
	if os.Getenv("TESTCONTAINERS_RYUK_DISABLED") == "" {
		return os.Setenv("TESTCONTAINERS_RYUK_DISABLED", "true")
	}
	return nil
}

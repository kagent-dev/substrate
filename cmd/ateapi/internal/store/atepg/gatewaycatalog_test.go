// Copyright 2026 The Agent Substrate Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package atepg

import (
	"context"
	"io"
	"testing"

	"github.com/jackc/pgx/v5"
	tcexec "github.com/testcontainers/testcontainers-go/exec"

	"go.ate.dev/substrate/pkg/postgressetup"
)

// TestGatewayCatalogSetupScript runs the bundled installers' whole setup, then
// signs in as the gateway's login. The shipped login has no password, so the
// test gives it one.
func TestGatewayCatalogSetupScript(t *testing.T) {
	admin := requirePool(t)
	ctx := t.Context()
	const (
		scriptPath = "/tmp/gateway-catalog-setup.sql"
		password   = "test-gateway-password"
	)
	script := "BEGIN;\n" + postgressetup.SQL() + "\n" + postgressetup.GatewayCatalogSQL() + "\nCOMMIT;\n"
	if err := containerPG.CopyToContainer(ctx, []byte(script), scriptPath, 0o600); err != nil {
		t.Fatalf("copying setup script to PostgreSQL container: %v", err)
	}
	config := postgressetup.DefaultConfig()
	reset := func() {
		// Not t.Context(), which is canceled before cleanup.
		_, err := admin.Exec(context.Background(), `DROP SCHEMA IF EXISTS agentgateway CASCADE;
			DO $$ BEGIN
				IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'agentgateway_user') THEN
					DROP OWNED BY agentgateway_user;
					DROP ROLE agentgateway_user;
				END IF;
			END $$`)
		if err != nil {
			t.Errorf("removing the gateway's login and schema: %v", err)
		}
		resetPostgresSetup(t, admin, config)
	}
	reset()
	t.Cleanup(reset)
	runSetup := func() {
		t.Helper()
		command := append([]string{"psql", "--no-psqlrc", "--set=ON_ERROR_STOP=1", "--username", "atepg", "--dbname", "atepg"}, config.PSQLArgs()...)
		code, output, err := containerPG.Exec(ctx, append(command, "--file="+scriptPath), tcexec.Multiplexed())
		if err != nil {
			t.Fatal(err)
		}
		detail, err := io.ReadAll(output)
		if err != nil {
			t.Fatal(err)
		}
		if code != 0 {
			t.Fatalf("setup exited %d: %s", code, detail)
		}
	}

	runSetup()
	if _, err := admin.Exec(ctx, "ALTER ROLE "+postgressetup.GatewayCatalogUser+" PASSWORD '"+password+"'"); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(containerDSN)
	if err != nil {
		t.Fatal(err)
	}
	cfg.User, cfg.Password = postgressetup.GatewayCatalogUser, password
	gateway, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connecting as the gateway: %v", err)
	}
	defer gateway.Close(ctx)

	// The gateway names its tables without a schema.
	if _, err := gateway.Exec(ctx, "CREATE TABLE catalog_probe (id text); INSERT INTO catalog_probe VALUES ('gpt-5')"); err != nil {
		t.Fatalf("creating a catalog table: %v", err)
	}
	if err := admin.QueryRow(ctx, "SELECT FROM agentgateway.catalog_probe").Scan(); err != nil {
		t.Errorf("reading the table from the gateway's schema: %v", err)
	}
	for _, statement := range []string{
		"CREATE TABLE substrate.catalog_probe (id text)",
		"CREATE TABLE public.catalog_probe (id text)",
		"CREATE SCHEMA other_catalog",
		"CREATE ROLE other_login",
		"SET ROLE " + postgressetup.ReadWriteRole,
	} {
		if _, err := gateway.Exec(ctx, statement); err == nil {
			t.Errorf("the gateway's login ran %q, want permission denied", statement)
		}
	}
	for _, user := range []string{postgressetup.OwnerUser, postgressetup.ReadWriteUser} {
		var reaches bool
		if err := admin.QueryRow(ctx, "SELECT has_schema_privilege($1, $2, 'USAGE')", user, postgressetup.GatewayCatalogSchema).Scan(&reaches); err != nil {
			t.Fatal(err)
		}
		if reaches {
			t.Errorf("%s can use the gateway's schema", user)
		}
	}

	// A second run keeps the catalog and removes the password.
	runSetup()
	var rows int
	if err := admin.QueryRow(ctx, "SELECT count(*) FROM agentgateway.catalog_probe").Scan(&rows); err != nil || rows != 1 {
		t.Errorf("catalog rows after a second setup = %d, %v; want 1", rows, err)
	}
	var hasPassword bool
	if err := admin.QueryRow(ctx, "SELECT rolpassword IS NOT NULL FROM pg_authid WHERE rolname = $1", postgressetup.GatewayCatalogUser).Scan(&hasPassword); err != nil || hasPassword {
		t.Errorf("gateway login has a password = %t, %v; want none", hasPassword, err)
	}
}

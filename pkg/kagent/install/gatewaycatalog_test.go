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

package install

import (
	"context"
	"strings"
	"testing"

	"go.ate.dev/substrate/pkg/postgressetup"
)

// The bundled database admits the gateway's catalog login, and the chart gets
// that login's certificate and connection string. The catalog itself stays the
// user's choice.
func TestBundledPostgresPreparesTheGatewayCatalog(t *testing.T) {
	manifest, err := postgresManifest()
	if err != nil {
		t.Fatal(err)
	}
	if rule := "hostssl atepg " + postgressetup.GatewayCatalogUser + " all cert\n"; !strings.Contains(string(manifest), rule) {
		t.Errorf("pg_hba.conf has no rule %q", rule)
	}

	var dsn string
	for _, s := range bundledConnectionSecrets() {
		if s.Name == "agentgateway-postgres" {
			dsn = s.StringData["connectionString"]
		}
	}
	const want = "postgresql://agentgateway_user@postgres.ate-system.svc:5432/atepg?sslmode=verify-full&sslrootcert=/run/servicedns.podcert.ate.dev/trust-bundle.pem&sslcert=/run/postgres.podcert.ate.dev/agentgateway_user.pem&sslkey=/run/postgres.podcert.ate.dev/agentgateway_user.pem"
	if dsn != want {
		t.Errorf("connection string = %q, want %q", dsn, want)
	}

	for _, tc := range []struct {
		postgres PostgresType
		want     any
	}{{PostgresBundled, true}, {PostgresExternal, nil}} {
		in := &Installer{opts: Options{Config: Config{Postgres: Postgres{Type: tc.postgres}, ObjectStore: ObjectStore{Type: ObjectStoreGCS}}}}
		_, forced, err := in.substrateValues(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if got := lookup(forced, "atenetEgress", "catalog", "clientCertificate", "enabled"); got != tc.want {
			t.Errorf("%s: clientCertificate.enabled = %v, want %v", tc.postgres, got, tc.want)
		}
		if got := lookup(forced, "atenetEgress", "catalog", "enabled"); got != nil {
			t.Errorf("%s: catalog.enabled = %v, want it left to the user", tc.postgres, got)
		}
	}
}

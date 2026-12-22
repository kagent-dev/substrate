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

package postgressetup

import _ "embed"

const (
	// GatewayCatalogUser is the login of the egress gateway's catalog of models
	// and MCP servers.
	GatewayCatalogUser = "agentgateway_user"
	// GatewayCatalogSchema holds the catalog's tables.
	GatewayCatalogSchema = "agentgateway"
)

//go:embed gatewaycatalog.sql
var gatewayCatalogSQL string

// GatewayCatalogSQL returns the SQL that creates the gateway's login and
// schema. Run it as an administrator, after SQL when both prepare one
// database. It takes no variables, and the caller owns the surrounding
// transaction. The login has no password: it authenticates with a certificate.
func GatewayCatalogSQL() string { return gatewayCatalogSQL }

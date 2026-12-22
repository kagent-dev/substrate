#!/usr/bin/env bash

# Copyright 2026 The Agent Substrate Authors
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#      http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Prints the fork test modules, one directory per line: each root-level
# <name>e2e/ directory whose go.mod declares module go.ate.dev/substrate/<name>e2e.
# That module path lets the suites import the repository's internal packages.
# CI runs every module printed here; see kagente2e/README.md.

set -o errexit -o nounset -o pipefail

ROOT="$(git rev-parse --show-toplevel)"
cd "${ROOT}"

for gomod in *e2e/go.mod; do
	[[ -f "${gomod}" ]] || continue
	dir="${gomod%/go.mod}"
	if [[ "$(go -C "${dir}" list -m)" == "go.ate.dev/substrate/${dir}" ]]; then
		echo "${dir}"
	fi
done

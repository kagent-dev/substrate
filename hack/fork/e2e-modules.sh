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
#
# It fails, printing nothing, when kagente2e is missing or when any root-level
# <name>e2e/go.mod declares another module path or can't be read, so CI never
# passes by running no fork tests.

set -o errexit -o nounset -o pipefail

ROOT="$(git rev-parse --show-toplevel)"
cd "${ROOT}"

modules=()
for gomod in *e2e/go.mod; do
	[[ -f "${gomod}" ]] || continue
	dir="${gomod%/go.mod}"
	if ! path="$(go -C "${dir}" list -m)"; then
		echo "hack/fork/e2e-modules.sh: can't read ${gomod}" >&2
		exit 1
	fi
	if [[ "${path}" != "go.ate.dev/substrate/${dir}" ]]; then
		echo "hack/fork/e2e-modules.sh: ${gomod} declares ${path}, want go.ate.dev/substrate/${dir}" >&2
		exit 1
	fi
	modules+=("${dir}")
done

if [[ " ${modules[*]-} " != *" kagente2e "* ]]; then
	echo "hack/fork/e2e-modules.sh: kagente2e/go.mod is missing" >&2
	exit 1
fi
printf '%s\n' "${modules[@]}"

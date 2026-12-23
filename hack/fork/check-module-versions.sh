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

# Fails when a fork test module builds a package from a dependency at another
# version than the root module ships. Each module replaces go.ate.dev/substrate
# with ../, so Go builds the repository's packages with the module's
# dependency versions, and the tests then check code against dependencies the
# release does not ship.
#
# `go mod tidy -diff` cannot catch this, because tidy never lowers a version.
# It happens when a module is copied from a newer branch, such as a backport
# to a release branch, or when a dependency bump changes only one go.mod.
#
# Usage: hack/fork/check-module-versions.sh MODULE...

set -o errexit -o nounset -o pipefail

ROOT="$(git rev-parse --show-toplevel)"
cd "${ROOT}"

format='{{.Path}} {{with .Replace}}{{.Path}}@{{.Version}}{{else}}{{.Version}}{{end}}'
# The root vendors its dependencies, which `go list -m all` cannot read.
shipped="$(go list -mod=readonly -m -f "${format}" all | sort)"
failed=0
for module in "$@"; do
	built="$(go -C "${module}" list -deps -test -f "{{with .Module}}${format}{{end}}" ./... | sort -u)"
	# Main modules have no version, so the join leaves them two fields.
	mismatches="$(join <(echo "${shipped}") <(echo "${built}") | awk 'NF == 3 && $2 != $3')"
	if [[ -n "${mismatches}" ]]; then
		{
			echo "hack/fork/check-module-versions.sh: ${module} builds these dependencies at other versions than go.mod ships:"
			echo "  module go.mod ${module}/go.mod"
			while read -r line; do echo "  ${line}"; done <<< "${mismatches}"
			echo "Align them: go -C ${module} mod edit -require=MODULE@VERSION ... && go -C ${module} mod tidy"
		} >&2
		failed=1
	fi
done
exit "${failed}"

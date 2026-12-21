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

# Runs the kagente2e suites against a kind cluster, as hack/run-e2e-kind.sh does
# for the upstream suites.
#
# Usage: kagente2e/run-e2e.sh [packages...] [go-test-flags] [-args [e2e-flags]]
#
# Packages default to every e2e suite except ./insecure, which needs its own
# install (see README.md). The contract tests need no cluster; run them with
# `go -C kagente2e test ./contract/...`.

set -o errexit -o nounset -o pipefail

ROOT="$(git rev-parse --show-toplevel)"
cd "${ROOT}/kagente2e"

export NO_DEV_ENV="true"
export KO_DOCKER_REPO="${KO_DOCKER_REPO:-localhost:5001}"
export KO_DEFAULTPLATFORMS="${KO_DEFAULTPLATFORMS:-linux/$(go env GOARCH)}"
export BUCKET_NAME="ate-snapshots"
export SNAPSHOT_LOCATION="gs://${BUCKET_NAME}/"
KIND_CLUSTER_NAME="${KIND_CLUSTER_NAME:-kind}"
export KUBECTL_CONTEXT="${KUBECTL_CONTEXT:-kind-${KIND_CLUSTER_NAME}}"

packages=()
while [[ "$#" -gt 0 && "$1" == ./* ]]; do
	packages+=("$1")
	shift
done
if [[ "${#packages[@]}" -eq 0 ]]; then
	packages=(./credentials ./identity ./install ./workers)
fi

go_test_args=()
e2e_args=()
found_args_sep=false
for arg in "$@"; do
	if [[ "${arg}" == "-args" ]]; then
		found_args_sep=true
		continue
	fi
	if [[ "${found_args_sep}" == "true" ]]; then
		e2e_args+=("${arg}")
	else
		go_test_args+=("${arg}")
	fi
done

test_argv=("${packages[@]}" -p "${E2E_PARALLELISM:-4}" -parallel "${E2E_TEST_PARALLELISM:-8}" -timeout "${E2E_TIMEOUT:-30m}")
test_argv+=(${go_test_args[@]+"${go_test_args[@]}"})
test_argv+=(-args --e2e --kube-context "${KUBECTL_CONTEXT}")
test_argv+=(${e2e_args[@]+"${e2e_args[@]}"})

if [[ -z "${E2E_JUNIT_FILE:-}" && "${CI:-}" == "true" ]]; then
	echo "kagente2e/run-e2e.sh: E2E_JUNIT_FILE must be set when CI=true." >&2
	exit 1
fi

if [[ -n "${E2E_JUNIT_FILE:-}" ]]; then
	mkdir -p "$(dirname "${E2E_JUNIT_FILE}")"
	# Claim the path first so a run killed part-way still owes junittool a file.
	go -C "${ROOT}/tools/junittool" run . register "${E2E_JUNIT_FILE}"
	exec "${ROOT}/hack/run-tool.sh" gotestsum \
		--junitfile "${E2E_JUNIT_FILE}" \
		--jsonfile "${E2E_JUNIT_FILE%.xml}.json" \
		--format standard-verbose \
		-- "${test_argv[@]}"
fi

exec go test -v "${test_argv[@]}"

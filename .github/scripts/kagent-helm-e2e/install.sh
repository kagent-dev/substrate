#!/usr/bin/env bash

# Copyright 2026 The Agent Substrate Authors
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Install Agent Substrate on kind with kubectl ate install, from the charts in
# this checkout and the images "Build chart images" pushed.
set -o errexit -o nounset -o pipefail

ROOT="$(cd "$(dirname "$0")/../../.." && pwd)"
cd "${ROOT}"

go build -o bin/kubectl-ate ./cmd/kubectl-ate

# INSECURE=1 makes ateapi dial atelet, and atelet serve, without TLS, for the
# kagente2e/insecure lane. ACTOR_WORKFLOW_DEADLINE sets ateapi's
# --actor-workflow-deadline, for the kagente2e/faults lane. Helm replaces
# lists, so every ateapi argument goes in one extraArgs list.
atelet_insecure_arg=""
ateapi_args=()
if [[ "${INSECURE:-}" == "1" ]]; then
  atelet_insecure_arg="        - --grpc-insecure"
  ateapi_args+=(--atelet-insecure)
fi
if [[ -n "${ACTOR_WORKFLOW_DEADLINE:-}" ]]; then
  ateapi_args+=("--actor-workflow-deadline=${ACTOR_WORKFLOW_DEADLINE}")
fi
ateapi_values=""
if (( ${#ateapi_args[@]} > 0 )); then
  ateapi_values="      ateApi:
        extraArgs:"
  for arg in "${ateapi_args[@]}"; do
    ateapi_values+=$'\n'"        - ${arg}"
  done
fi

# Each fork test module's suites keep the chart values they need in a
# values.yaml beside them. Helm replaces lists rather than merging them, so two
# files that set the same list keep only the later one.
fork_values=""
modules="$(hack/fork/e2e-modules.sh)"
for module in ${modules}; do
  for f in "${module}"/*/values.yaml; do
    if [[ -f "${f}" ]]; then
      fork_values+="    - ${f}"$'\n'
    fi
  done
done

# valuesFiles resolve against the current directory for a config on stdin.
bin/kubectl-ate install --chart-dir ./kagent-charts -c - <<EOF
timeout: 10m
microvm:
  enabled: true
releases:
  all:
    values:
      image:
        registry: localhost:5001
        tag: "${VERSION}"
      # atelet's preview gates must match substrate's.
      preview: [ALL]
      otel:
        endpoint: http://opentelemetry-collector.otel-system.svc:4317
  atelet:
    values:
      atelet:
        extraArgs:
        - --localhost-registry-replacement=kind-registry:5000
        - --snapshot-upload-delay=2s
        - --snapshot-detach-delay=30s
${atelet_insecure_arg}
  substrate:
    valuesFiles:
    - internal/e2e/suites/parking/values.yaml
${fork_values}    values:
      atenetRouter:
        ingressAllowedSPIFFEIDs:
        - spiffe://cluster.local/ns/ate-e2e-router-client/sa/router-client
      atenetEgress:
        # Networking tests assert the debug-level CONNECT tunnel log.
        agentgateway:
          logLevel: debug
${ateapi_values}
EOF

bin/kubectl-ate status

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

set -o errexit -o nounset -o pipefail

# Test setup only, for TestPrivateRegistryPull: creates the login and the CA
# of a private registry before atelet is installed with them. It makes a CA, a
# serving certificate for the registry the test deploys, and a password, and
# stores them as:
#   ate-e2e-registry/registry-tls       the registry's certificate and key
#   ate-e2e-registry/registry-login     the username:password it accepts
#   ate-system/e2e-registry-login       the docker-registry Secret for atelet
#   ate-system/e2e-registry-ca          the CA ConfigMap for atelet
# atelet reads the CA at startup, so a rerun keeps the existing CA.
context="${KUBECTL_CONTEXT:-kind-${KIND_CLUSTER_NAME:-kind}}"
namespace="ate-e2e-registry"
host="registry.${namespace}.svc.cluster.local"
username="e2e-robot"

if kubectl --context "${context}" -n ate-system get configmap e2e-registry-ca > /dev/null 2>&1; then
  echo "ate-system/e2e-registry-ca exists; keeping the private registry setup"
  exit 0
fi

dir="$(mktemp -d)"
trap 'rm -rf "${dir}"' EXIT

openssl req -x509 -newkey rsa:2048 -nodes -days 365 -subj "/CN=e2e private registry CA" \
  -keyout "${dir}/ca.key" -out "${dir}/ca.crt" 2> /dev/null
openssl req -newkey rsa:2048 -nodes -subj "/CN=${host}" \
  -keyout "${dir}/tls.key" -out "${dir}/tls.csr" 2> /dev/null
printf 'subjectAltName=DNS:%s,DNS:registry.%s.svc\nextendedKeyUsage=serverAuth\n' "${host}" "${namespace}" > "${dir}/ext.cnf"
openssl x509 -req -in "${dir}/tls.csr" -CA "${dir}/ca.crt" -CAkey "${dir}/ca.key" -CAcreateserial \
  -days 365 -extfile "${dir}/ext.cnf" -out "${dir}/tls.crt" 2> /dev/null
password="$(openssl rand -hex 16)"

apply() {
  kubectl --context "${context}" apply -f -
}
kubectl --context "${context}" create namespace "${namespace}" --dry-run=client -o yaml | apply
kubectl --context "${context}" -n "${namespace}" create secret tls registry-tls \
  --cert="${dir}/tls.crt" --key="${dir}/tls.key" --dry-run=client -o yaml | apply
kubectl --context "${context}" -n "${namespace}" create secret generic registry-login \
  --from-literal=login="${username}:${password}" --dry-run=client -o yaml | apply
kubectl --context "${context}" -n ate-system create secret docker-registry e2e-registry-login \
  --docker-server="${host}" --docker-username="${username}" --docker-password="${password}" \
  --dry-run=client -o yaml | apply
kubectl --context "${context}" -n ate-system create configmap e2e-registry-ca \
  --from-file=ca.crt="${dir}/ca.crt" --dry-run=client -o yaml | apply

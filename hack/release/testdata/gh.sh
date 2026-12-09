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

set -o errexit -o nounset -o pipefail

case "$*" in
  "api repos/"*"/releases/tags/"*)
    case "${RELEASE_TEST_STATE}" in
      missing) echo 'HTTP 404' >&2; exit 1 ;;
      published) echo false ;;
      draft) echo true ;;
      unavailable) echo 'HTTP 403' >&2; exit 1 ;;
      *) exit 2 ;;
    esac
    ;;
  "api repos/"*"/git/ref/tags/"*) ;;
  # draft-release.sh pipes raw API JSON to jq.
  "api repos/"*"/tags "*) echo '[{"name":"v1.0.0"}]' ;;
  "api repos/"*"/releases/generate-notes "*) echo '{"body":"Generated notes."}' ;;
  *) echo "unexpected gh arguments: $*" >&2; exit 2 ;;
esac

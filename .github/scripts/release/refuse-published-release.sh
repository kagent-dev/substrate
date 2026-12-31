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

# Fails if the tag VERSION has a published (non-draft) release in
# --- Start Kagent ---
# GITHUB_REPOSITORY. Publishing a release's artifacts again replaces the digests
# --- End Kagent ---
# that operators install by tag, so it is refused once the release is
# published, whether or not the run asked to overwrite.
#
#   GITHUB_REPOSITORY=<owner/repo> VERSION=<tag> GH_TOKEN=<token> \
#     .github/scripts/release/refuse-published-release.sh
#
# A draft is not returned by tag, so a 404 means there is no published
# release. Any other failure stops the script. A release the API returns is
# treated as published unless it says it is a draft.
#
# --- Start Kagent ---
# Used by the image and chart publishers in .github/workflows/release.yaml.
# --- End Kagent ---

set -o errexit -o nounset -o pipefail

errfile="$(mktemp)"
trap 'rm -f "${errfile}"' EXIT

if draft="$(gh api "repos/${GITHUB_REPOSITORY}/releases/tags/${VERSION}" --jq .draft 2>"${errfile}")"; then
  if [[ "${draft}" != true ]]; then
    # --- Start Kagent ---
    echo "::error::${VERSION} has a published release; its artifacts are not published again"
    # --- End Kagent ---
    exit 1
  fi
elif ! grep -q 'HTTP 404' "${errfile}"; then
  echo "::error::checking for a published ${VERSION} release: $(<"${errfile}")"
  exit 1
fi

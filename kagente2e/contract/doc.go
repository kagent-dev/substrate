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

// Package contract checks, in process, that the Kagent marker blocks in the
// shared internal/ packages, manifests/, and the manifests held in ate-setup's
// source still do what the fork relies on after a sync with upstream. Each
// test names the marker block it covers so a failure points at the block to
// re-apply.
//
// These tests import the substrate module as a library and never live next
// to the code they check, so an upstream sync cannot delete or rewrite them.
package contract

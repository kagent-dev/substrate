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

package forktest

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.ate.dev/substrate/api/ateapi/v1"
	"go.ate.dev/substrate/internal/e2e"
)

// CreateActor creates actor atespace/name from template, first removing any
// actor an earlier run left behind: actor records outlive the fixture
// namespace. The actor is suspended and deleted when t ends, under a fresh
// context so cleanup still runs after t.Context is canceled.
func CreateActor(t *testing.T, ctx context.Context, atespace, name, template string) *ateapi.ObjectRef {
	t.Helper()
	clients := e2e.GetClients()
	ref := &ateapi.ObjectRef{Atespace: atespace, Name: name}
	removeActor(ctx, clients, ref)
	if _, err := clients.SubstrateAPI.CreateActor(ctx, &ateapi.CreateActorRequest{Actor: &ateapi.Actor{
		Metadata:      &ateapi.ResourceMetadata{Atespace: atespace, Name: name},
		ActorTemplate: &ateapi.ObjectRef{Atespace: atespace, Name: template},
	}}); err != nil {
		t.Fatalf("CreateActor %s/%s: %v", atespace, name, err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := removeActor(cleanupCtx, clients, ref); err != nil {
			t.Errorf("deleting actor %s/%s: %v", atespace, name, err)
		}
	})
	return ref
}

// removeActor suspends and deletes ref, treating an actor that is already
// gone as removed.
func removeActor(ctx context.Context, clients *e2e.Clients, ref *ateapi.ObjectRef) error {
	_, _ = clients.SubstrateAPI.SuspendActor(ctx, &ateapi.SuspendActorRequest{Actor: ref})
	_, err := clients.SubstrateAPI.DeleteActor(ctx, &ateapi.DeleteActorRequest{Actor: ref})
	if status.Code(err) == codes.NotFound {
		return nil
	}
	return err
}

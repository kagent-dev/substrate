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

package install

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// fakeHeader reports the bucket missing for the first misses calls.
type fakeHeader struct {
	misses int
	calls  int
}

func (f *fakeHeader) HeadBucket(context.Context, *s3.HeadBucketInput, ...func(*s3.Options)) (*s3.HeadBucketOutput, error) {
	f.calls++
	if f.calls <= f.misses {
		return nil, &s3types.NotFound{}
	}
	return &s3.HeadBucketOutput{}, nil
}

func TestWaitForBucketWaitsForTheBucketJob(t *testing.T) {
	h := &fakeHeader{misses: 3}
	if err := waitForBucket(t.Context(), h, "ate-snapshots", time.Millisecond, time.Second); err != nil {
		t.Fatalf("waitForBucket: %v", err)
	}
	if h.calls != 4 {
		t.Errorf("HeadBucket calls = %d, want 4: three misses, then the bucket", h.calls)
	}
}

func TestWaitForBucketNamesTheBucketOnTimeout(t *testing.T) {
	h := &fakeHeader{misses: 1 << 30}
	err := waitForBucket(t.Context(), h, "ate-snapshots", time.Millisecond, 20*time.Millisecond)
	if err == nil {
		t.Fatal("waitForBucket returned nil for a bucket that never appears")
	}
	for _, want := range []string{"ate-snapshots", "rustfs-bucket-init", "NotFound"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

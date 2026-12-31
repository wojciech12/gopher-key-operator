/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import "testing"

// Plan step 3: the operator watches only its own namespace, so it refuses
// WATCH_NAMESPACE values that name more than one, or all of them.
func TestWatchNamespace(t *testing.T) {
	if got, err := watchNamespace("identity"); err != nil || got != "identity" {
		t.Fatalf("watchNamespace(identity) = %q, %v", got, err)
	}
	for _, value := range []string{"", " ", "identity,other", "identity,"} {
		if got, err := watchNamespace(value); err == nil {
			t.Errorf("watchNamespace(%q) = %q, want an error", value, got)
		}
	}
}

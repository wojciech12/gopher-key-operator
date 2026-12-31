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

package controller

import "testing"

// Plan step 3: a change of what a Secret or ConfigMap holds changes the hash,
// also where the bytes of the names, keys and values in a row stay the same.
func TestContentHashKeepsPartsApart(t *testing.T) {
	hash := func(data map[string][]byte) string {
		return contentHash([]string{"db"}, map[string]map[string][]byte{"db": data})
	}
	for _, pair := range [][2]map[string][]byte{
		{{"a": []byte("bc")}, {"ab": []byte("c")}},
		{{"a": []byte("b"), "c": []byte("")}, {"a": []byte("bc")}},
	} {
		if hash(pair[0]) == hash(pair[1]) {
			t.Errorf("%q and %q have the same hash", pair[0], pair[1])
		}
	}
}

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

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"testing"

	"k8s.io/klog/v2"
	ctrl "sigs.k8s.io/controller-runtime"
)

// Log tools read one JSON object per line, from every library that logs.
func TestLogLinesAreJSON(t *testing.T) {
	var written bytes.Buffer
	opts := logOptions()
	opts.DestWriter = &written
	setLogger(opts)

	ctrl.Log.V(1).Info("Left out at info level")
	ctrl.Log.Error(errors.New("there is no Secret db"), "Failed to reconcile")
	klog.InfoS("From klog")
	log.Print("From the log package")

	lines := slices.Collect(strings.Lines(written.String()))
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want 3:\n%s", len(lines), written.String())
	}
	for _, line := range lines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Errorf("not a JSON line: %s", line)
		}
		if _, ok := entry["stacktrace"]; ok {
			t.Errorf("a stack trace in %s", line)
		}
	}
}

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

// Plan step 3: these are read from the API server. A cache would need rights
// the Role does not give, or could lag behind the pods that are still running.
func TestReadsThatSkipTheCache(t *testing.T) {
	disabled := clientOptions().Cache.DisableFor
	uncached := make([]string, 0, len(disabled))
	for _, object := range disabled {
		uncached = append(uncached, fmt.Sprintf("%T", object))
	}
	for _, want := range []string{"*v1.Secret", "*v1.ConfigMap", "*v1.StatefulSet", "*v1.Pod", "*v1.Job", "*v1.Event",
		"*v2alpha1.KeycloakOIDCClient", "*v2alpha1.KeycloakSAMLClient"} {
		if !slices.Contains(uncached, want) {
			t.Errorf("%s is read through the cache", want)
		}
	}
}

// Plan step 3: the operator's proxy settings go on to the server.
func TestProxySettingsReachTheReconciler(t *testing.T) {
	want := map[string]string{
		"HTTP_PROXY":  "http://proxy.example.com:3128",
		"HTTPS_PROXY": "http://proxy.example.com:3129",
		"NO_PROXY":    ".cluster.local",
	}
	for name, value := range want {
		t.Setenv(name, value)
	}
	if got := keycloakReconciler(nil, nil).ProxyEnv; !maps.Equal(got, want) {
		t.Errorf("proxy settings %v, want %v", got, want)
	}
}

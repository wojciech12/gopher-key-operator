package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReportsEachFindingOnce(t *testing.T) {
	file := func(content string) string {
		name := filepath.Join(t.TempDir(), "in.json")
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	var in inputs
	for _, err := range []error{
		in.readReleases(file(`[{"tag_name":"26.8.4"},{"tag_name":"26.10.0"},{"tag_name":"26.9.0"},
			{"tag_name":"26.8.3"},{"tag_name":"nightly","prerelease":true}]`)),
		in.readGovulncheck(file(`{"config":{}}
			{"osv":{"id":"GO-two","aliases":["GHSA-two","CVE-2"]}}
			{"finding":{"osv":"GO-two","trace":[{"module":"stdlib","function":"F"}]}}
			{"finding":{"osv":"GO-two","trace":[{"module":"golang.org/x/net","function":"F"}]}}
			{"finding":{"osv":"GO-required","trace":[{"module":"a"}]}}
			{"finding":{"osv":"GO-called","fixed_version":"v1.2.0","trace":[{"module":"b","function":"F"}]}}
			{"finding":{"osv":"GO-called","fixed_version":"v1.2.0","trace":[{"module":"b","function":"G"}]}}`)),
		in.readScan("image 0.1.0=" + file(`{"ArtifactName":"x","Results":[{"Vulnerabilities":[
			{"VulnerabilityID":"CVE-1","PkgName":"tzdata"}]}]}`)),
		in.readScan("main=" + file(`{"ArtifactName":"y","Results":[{"Vulnerabilities":[
			{"VulnerabilityID":"CVE-2","PkgName":"stdlib"}]}]}`)),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}

	title, body, err := in.report("26.8.4", "")
	if err != nil {
		t.Fatal(err)
	}
	const want = "security-watch: Keycloak 26.10.0 is newer than the pinned 26.8.4, known vulnerabilities: 4"
	if title != want {
		t.Errorf("title = %q, want %q", title, want)
	}
	for _, part := range []string{"26.9.0", "main: GO-called in `b`, fixed in v1.2.0",
		"image 0.1.0: CVE-1 in `tzdata`, fixed in no release yet",
		"main: CVE-2 in `stdlib`", "main: CVE-2 in `golang.org/x/net`"} {
		if !strings.Contains(body, part) {
			t.Errorf("body lacks %q:\n%s", part, body)
		}
	}
	for _, part := range []string{"26.8.3", "GO-required", "GO-two", "nightly"} {
		if strings.Contains(body, part) {
			t.Errorf("body has %q:\n%s", part, body)
		}
	}

	if title, body, _ := in.report("26.8.4", body); title != "" {
		t.Errorf("a second run opens %q:\n%s", title, body)
	}
}

func TestAScanThatDidNotRunIsNotClean(t *testing.T) {
	name := filepath.Join(t.TempDir(), "empty.json")
	if err := os.WriteFile(name, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var in inputs
	if in.readGovulncheck(name) == nil || in.readScan("main="+name) == nil {
		t.Error("an empty report was accepted")
	}
}

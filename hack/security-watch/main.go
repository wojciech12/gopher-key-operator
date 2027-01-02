// Command security-watch decides what the daily check reports. It reads what run.sh collected and
// prints the title of an issue on the first line and its body after it, or nothing when no finding
// is new. A finding is new when no earlier issue names it.
package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"
)

// finding is one line of an issue. The line starts with its key, by which a later run finds it there
// and reports it only once.
type finding struct{ key, fixed string }

func main() {
	var in inputs
	pin := flag.String("pin", "", "the pinned Keycloak release")
	flag.Func("releases", "GitHub's list of Keycloak releases", in.readReleases)
	flag.Func("govulncheck", "the JSON of govulncheck on main", in.readGovulncheck)
	flag.Func("scan", "TARGET=FILE, the JSON of a Trivy scan of TARGET; may be repeated", in.readScan)
	issues := flag.String("issues", "", "the bodies of the earlier issues")
	flag.Parse()

	earlier, err := os.ReadFile(*issues)
	if err != nil {
		log.Fatal(err)
	}
	title, body, err := in.report(*pin, string(earlier))
	if err != nil {
		log.Fatal(err)
	}
	if title != "" {
		fmt.Printf("%s\n%s", title, body)
	}
}

type inputs struct {
	releases        []string
	vulnerabilities []finding
}

func (in *inputs) readReleases(file string) error {
	var releases []struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, &releases); err != nil {
		return err
	}
	for _, r := range releases {
		if !r.Draft && !r.Prerelease {
			in.releases = append(in.releases, r.Tag)
		}
	}
	return nil
}

// readGovulncheck keeps the vulnerabilities our code calls, as govulncheck's text output does. Its
// JSON also lists those of modules and packages that are only required or imported.
func (in *inputs) readGovulncheck(file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	scanned := false
	// govulncheck names a vulnerability GO-..., and Trivy by its CVE or else its GHSA name.
	names := map[string]string{}
	for messages := json.NewDecoder(bytes.NewReader(data)); ; {
		var message struct {
			Config *struct{} `json:"config"`
			OSV    *struct {
				ID      string   `json:"id"`
				Aliases []string `json:"aliases"`
			} `json:"osv"`
			Finding *struct {
				OSV   string `json:"osv"`
				Fixed string `json:"fixed_version"`
				Trace []struct {
					Module   string `json:"module"`
					Function string `json:"function"`
				} `json:"trace"`
			} `json:"finding"`
		}
		if err := messages.Decode(&message); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return err
		}
		scanned = scanned || message.Config != nil
		if osv := message.OSV; osv != nil {
			for _, prefix := range []string{"CVE-", "GHSA-"} {
				i := slices.IndexFunc(osv.Aliases, func(a string) bool { return strings.HasPrefix(a, prefix) })
				if i >= 0 {
					names[osv.ID] = osv.Aliases[i]
					break
				}
			}
		}
		f := message.Finding
		if f == nil || len(f.Trace) == 0 || f.Trace[0].Function == "" {
			continue
		}
		in.add("main", cmp.Or(names[f.OSV], f.OSV), f.Trace[0].Module, f.Fixed)
	}
	if !scanned {
		return fmt.Errorf("%s holds no govulncheck scan", file)
	}
	return nil
}

func (in *inputs) readScan(value string) error {
	target, file, ok := strings.Cut(value, "=")
	if !ok {
		return fmt.Errorf("want TARGET=FILE, got %q", value)
	}
	var report struct {
		ArtifactName string `json:"ArtifactName"`
		Results      []struct {
			Vulnerabilities []struct {
				ID      string `json:"VulnerabilityID"`
				Package string `json:"PkgName"`
				Fixed   string `json:"FixedVersion"`
			} `json:"Vulnerabilities"`
		} `json:"Results"`
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return err
	}
	if report.ArtifactName == "" {
		return fmt.Errorf("%s holds no Trivy scan", file)
	}
	for _, result := range report.Results {
		for _, v := range result.Vulnerabilities {
			in.add(target, v.ID, v.Package, v.Fixed)
		}
	}
	return nil
}

func (in *inputs) add(target, id, module, fixed string) {
	if fixed == "" {
		fixed = "no release yet"
	}
	f := finding{key: fmt.Sprintf("%s: %s in `%s`", target, id, module), fixed: fixed}
	// govulncheck names a vulnerability once per call, and each platform's image has the same ones.
	if !slices.ContainsFunc(in.vulnerabilities, func(o finding) bool { return o.key == f.key }) {
		in.vulnerabilities = append(in.vulnerabilities, f)
	}
}

// report returns the issue for the findings that earlier does not name.
func (in *inputs) report(pin, earlier string) (title, body string, err error) {
	pinned, ok := parse(pin)
	if !ok {
		return "", "", fmt.Errorf("the pin %q is no release such as 26.8.4", pin)
	}
	isNew := func(key string) bool { return !strings.Contains(earlier, key) }
	// A release is found by the end of its link.
	releaseKey := func(r string) string { return "/releases/tag/" + r + ")" }
	var newer []string
	for _, r := range in.releases {
		if version, ok := parse(r); ok && slices.Compare(version, pinned) > 0 && isNew(releaseKey(r)) {
			newer = append(newer, r)
		}
	}
	slices.SortFunc(newer, func(a, b string) int {
		x, _ := parse(a)
		y, _ := parse(b)
		return slices.Compare(y, x)
	})
	vulnerable := slices.DeleteFunc(slices.Clone(in.vulnerabilities), func(f finding) bool { return !isNew(f.key) })

	var titles []string
	var text strings.Builder
	if len(newer) > 0 {
		titles = append(titles, fmt.Sprintf("Keycloak %s is newer than the pinned %s", newer[0], pin))
		text.WriteString("## Keycloak releases newer than the pin\n\n")
		for _, r := range newer {
			fmt.Fprintf(&text, "* [%s](https://github.com/keycloak/keycloak%s\n", r, releaseKey(r))
		}
		text.WriteString("\nThe pin has not moved. See \"Move to a new Keycloak release\" in the README.\n\n")
	}
	if len(vulnerable) > 0 {
		titles = append(titles, fmt.Sprintf("known vulnerabilities: %d", len(vulnerable)))
		text.WriteString("## Known vulnerabilities\n\n")
		for _, f := range vulnerable {
			fmt.Fprintf(&text, "* %s, fixed in %s\n", f.key, f.fixed)
		}
		text.WriteString("\nA published image never changes: fixing it takes a new version.\n")
	}
	if len(titles) == 0 {
		return "", "", nil
	}
	return "security-watch: " + strings.Join(titles, ", "), text.String(), nil
}

// parse reads a release such as 26.8.4, and reports whether it is one.
func parse(release string) ([]int, bool) {
	var version []int
	for part := range strings.SplitSeq(release, ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		version = append(version, n)
	}
	return version, len(version) == 3
}

// Command security-watch decides what the daily check reports. It reads what run.sh collected and
// prints the title of an issue on the first line and its body after it, or nothing when no finding
// is new. A finding is new when no earlier issue carries its marker.
package main

import (
	"bytes"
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

// finding is one line of an issue. Its key marks it there, so that it is reported once.
type finding struct{ key, text string }

const marker = "<!-- watch:%s -->"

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
	for messages := json.NewDecoder(bytes.NewReader(data)); ; {
		var message struct {
			Config  *struct{} `json:"config"`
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
		f := message.Finding
		if f == nil || len(f.Trace) == 0 || f.Trace[0].Function == "" {
			continue
		}
		in.add("main", f.OSV, f.Trace[0].Module, f.Fixed)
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
	f := finding{
		key:  target + ":" + id,
		text: fmt.Sprintf("%s: %s in `%s`, fixed in %s", target, id, module, fixed),
	}
	// govulncheck names a vulnerability once per call, and each platform's image has the same ones.
	if !slices.ContainsFunc(in.vulnerabilities, func(o finding) bool { return o.key == f.key }) {
		in.vulnerabilities = append(in.vulnerabilities, f)
	}
}

// report returns the issue for the findings that earlier does not mark.
func (in *inputs) report(pin, earlier string) (title, body string, err error) {
	pinned, ok := parse(pin)
	if !ok {
		return "", "", fmt.Errorf("the pin %q is no release such as 26.8.4", pin)
	}
	isNew := func(f finding) bool { return !strings.Contains(earlier, fmt.Sprintf(marker, f.key)) }
	var newer []string
	for _, r := range in.releases {
		if version, ok := parse(r); ok && slices.Compare(version, pinned) > 0 && isNew(finding{key: "keycloak:" + r}) {
			newer = append(newer, r)
		}
	}
	slices.SortFunc(newer, func(a, b string) int {
		x, _ := parse(a)
		y, _ := parse(b)
		return slices.Compare(y, x)
	})
	vulnerable := slices.DeleteFunc(slices.Clone(in.vulnerabilities), func(f finding) bool { return !isNew(f) })

	var titles []string
	var text strings.Builder
	if len(newer) > 0 {
		titles = append(titles, fmt.Sprintf("Keycloak %s is newer than the pinned %s", newer[0], pin))
		text.WriteString("## Keycloak releases newer than the pin\n\n")
		for _, r := range newer {
			fmt.Fprintf(&text, "* [%s](https://github.com/keycloak/keycloak/releases/tag/%s) "+marker+"\n",
				r, r, "keycloak:"+r)
		}
		text.WriteString("\nThe pin has not moved. See \"Move to a new Keycloak release\" in the README.\n\n")
	}
	if len(vulnerable) > 0 {
		titles = append(titles, fmt.Sprintf("known vulnerabilities: %d", len(vulnerable)))
		text.WriteString("## Known vulnerabilities\n\n")
		for _, f := range vulnerable {
			fmt.Fprintf(&text, "* %s "+marker+"\n", f.text, f.key)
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

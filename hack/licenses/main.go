// Command licenses copies the licence texts of what is compiled into a program into a directory, which
// the image carries: many of those licences ask for their text beside the binary. It fails on a module
// that has none. Run it from the module root with the GOOS and GOARCH of the build, which choose what
// is compiled in, so build it first: "go run" would try to run it as a program of that platform.
//
//	go build -o /tmp/licenses ./hack/licenses
//	GOOS=linux GOARCH=amd64 /tmp/licenses -out /licenses ./cmd
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var licenseName = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|patents|copyright)([._-].*)?$`)

type module struct {
	Path    string
	Version string
	Dir     string
	Main    bool
	Replace *module
}

type pkg struct {
	Dir      string
	Standard bool
	Module   *module
}

func main() {
	out := flag.String("out", "", "The directory to copy the texts into.")
	flag.Parse()
	if *out == "" || flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: licenses -out DIR PACKAGE...")
		os.Exit(2)
	}
	if err := run(*out, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(out string, patterns []string) error {
	list, err := output("go", append([]string{"list", "-deps", "-json=Dir,Standard,Module"}, patterns...)...)
	if err != nil {
		return err
	}
	// The directories to search of each module: those of its compiled packages and every one above
	// them, since a module can bring code under another licence in a subdirectory.
	dirs := map[module]map[string]bool{}
	for decoder := json.NewDecoder(bytes.NewReader(list)); ; {
		var p pkg
		if err := decoder.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return err
		}
		if p.Standard || p.Module == nil || p.Module.Main {
			continue
		}
		m := *p.Module
		if m.Replace != nil {
			m = *m.Replace
		}
		key := module{Path: m.Path, Version: m.Version, Dir: m.Dir}
		if dirs[key] == nil {
			dirs[key] = map[string]bool{}
		}
		for dir := p.Dir; strings.HasPrefix(dir, m.Dir); dir = filepath.Dir(dir) {
			dirs[key][dir] = true
		}
	}
	for m, searched := range dirs {
		found := 0
		for dir := range searched {
			relative, err := filepath.Rel(m.Dir, dir)
			if err != nil {
				return err
			}
			n, err := copyTexts(dir, filepath.Join(out, filepath.FromSlash(m.Path)+"@"+m.Version, relative))
			if err != nil {
				return err
			}
			found += n
		}
		if found == 0 {
			return fmt.Errorf("no licence text in %s@%s", m.Path, m.Version)
		}
	}
	goroot, err := output("go", "env", "GOROOT")
	if err != nil {
		return err
	}
	dir := strings.TrimSpace(string(goroot))
	// Every program holds the runtime. Homebrew keeps this file outside GOROOT, and GOROOT's PATENTS
	// alone must not pass for it.
	if _, err := os.Stat(filepath.Join(dir, "LICENSE")); err != nil {
		return fmt.Errorf("no licence text of Go: %w", err)
	}
	_, err = copyTexts(dir, filepath.Join(out, "go"))
	return err
}

// copyTexts copies the licence texts directly in from into to, and says how many there were.
func copyTexts(from, to string) (int, error) {
	entries, err := os.ReadDir(from)
	if err != nil {
		return 0, err
	}
	copied := 0
	for _, entry := range entries {
		// Code named like a licence, such as license.go, is not one.
		if !entry.Type().IsRegular() || !licenseName.MatchString(entry.Name()) || filepath.Ext(entry.Name()) == ".go" {
			continue
		}
		text, err := os.ReadFile(filepath.Join(from, entry.Name()))
		if err != nil {
			return 0, err
		}
		if err := os.MkdirAll(to, 0o755); err != nil {
			return 0, err
		}
		if err := os.WriteFile(filepath.Join(to, entry.Name()), text, 0o644); err != nil {
			return 0, err
		}
		copied++
	}
	return copied, nil
}

func output(name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return out, nil
}

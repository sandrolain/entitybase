package main

import (
	"fmt"
	"os"
	"strings"
	"time"
)

func writeNotes(version, target string) error {
	if err := checkVersion(version); err != nil {
		return err
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		return err
	}
	notes, err := releaseNotes(string(changelog), version)
	if err != nil {
		return err
	}
	return os.WriteFile(target, absoluteLinks([]byte(notes), ".", version, func(string) bool { return false }), 0o644) // #nosec G306 G703 -- public text, path chosen by the caller
}

// releaseNotes returns the changelog section of version. A pre-release such as
// 1.0.0-rc.1 uses the section of 1.0.0, which may still be without a date.
func releaseNotes(changelog, version string) (string, error) {
	final, _, prerelease := strings.Cut(version, "-")
	var section strings.Builder
	found := false
	for line := range strings.Lines(changelog) {
		if heading, ok := strings.CutPrefix(line, "## "); ok {
			if found {
				break
			}
			name, date, _ := strings.Cut(strings.TrimSpace(heading), " - ")
			if name != final {
				continue
			}
			found = true
			if _, err := time.Parse(time.DateOnly, date); err != nil && !prerelease {
				return "", fmt.Errorf("the changelog section of %s needs its release date, such as \"## %s - 2027-01-31\"", final, final)
			}
			continue
		}
		if found {
			section.WriteString(line)
		}
	}
	notes := strings.TrimSpace(section.String())
	if notes == "" {
		return "", fmt.Errorf("the changelog has no section for %s", final)
	}
	if prerelease {
		notes = "This is a test version of " + final + ". Do not use it for data you care about.\n\n" + notes
	}
	return notes + "\n", nil
}

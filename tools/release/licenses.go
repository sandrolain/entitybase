package main

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var (
	licenseFile = regexp.MustCompile(`(?i)^(licen[cs]e|copying|copyright|notice|patents)([-_.].*)?$`)
	grantFile   = regexp.MustCompile(`(?i)^(licen[cs]e|copying)`)
)

const separator = "\n================================================================================\n"

// module is a library compiled into the binary, with the directories of the
// packages in use: some of them have a license of their own.
type module struct {
	name, root string
	packages   []string
}

// thirdPartyLicenses returns the license texts of Go, of every library in the
// binaries of all platforms, and of the libraries of the console.
func thirdPartyLicenses(ctx context.Context) ([]byte, error) {
	modules, err := listModules(ctx)
	if err != nil {
		return nil, err
	}
	root, err := output(ctx, nil, "go", "env", "GOROOT")
	if err != nil {
		return nil, err
	}
	root = strings.TrimSpace(root)
	modules = append([]module{{name: "Go standard library", root: root, packages: []string{root}}}, modules...)

	var out bytes.Buffer
	writeAll(&out, "Entitybase includes the following third-party software.\n")
	for _, m := range modules {
		text, err := moduleLicenses(m)
		if err != nil {
			return nil, err
		}
		writeAll(&out, separator, m.name, "\n\n", text)
	}
	console, err := os.ReadFile(filepath.Join(consoleDist, "licenses.txt"))
	if err != nil {
		return nil, fmt.Errorf("build the console first: %w", err)
	}
	writeAll(&out, separator, "Admin console\n\n", string(console))
	return out.Bytes(), nil
}

func listModules(ctx context.Context) ([]module, error) {
	found := map[string]*module{}
	for _, platform := range platforms {
		system, arch, _ := strings.Cut(platform, "/")
		list, err := output(ctx, []string{"CGO_ENABLED=0", "GOOS=" + system, "GOARCH=" + arch}, "go", "list", "-deps",
			"-f", "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}\t{{.Dir}}\t{{$.Dir}}{{end}}{{end}}", command)
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(list) {
			fields := strings.Split(strings.TrimRight(line, "\r\n"), "\t")
			if len(fields) != 3 {
				continue
			}
			m := found[fields[0]]
			if m == nil {
				m = &module{name: fields[0], root: fields[1]}
				found[fields[0]] = m
			}
			if !slices.Contains(m.packages, fields[2]) {
				m.packages = append(m.packages, fields[2])
			}
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("no libraries found for %s", command)
	}
	var modules []module
	for _, name := range slices.Sorted(maps.Keys(found)) {
		modules = append(modules, *found[name])
	}
	return modules, nil
}

// moduleLicenses joins the license files found from the packages in use up to
// the root of the module, and fails when the module grants no license.
func moduleLicenses(m module) (string, error) {
	files := map[string]bool{}
	for _, dir := range m.packages {
		for {
			relative, err := filepath.Rel(m.root, dir)
			if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("%s: package outside its module: %s", m.name, dir)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				return "", err
			}
			for _, entry := range entries {
				if !entry.IsDir() && filepath.Ext(entry.Name()) != ".go" && licenseFile.MatchString(entry.Name()) {
					files[filepath.Join(relative, entry.Name())] = true
				}
			}
			if relative == "." {
				break
			}
			dir = filepath.Dir(dir)
		}
	}
	var out strings.Builder
	granted := false
	for _, name := range slices.Sorted(maps.Keys(files)) {
		text, err := os.ReadFile(filepath.Join(m.root, name)) // #nosec G304 -- license of a dependency
		if err != nil {
			return "", err
		}
		granted = granted || (filepath.Dir(name) == "." && grantFile.MatchString(name) && len(bytes.TrimSpace(text)) > 0)
		writeAll(&out, "--- ", filepath.ToSlash(name), " ---\n\n", strings.TrimRight(string(text), "\n"), "\n\n")
	}
	if !granted {
		return "", fmt.Errorf("%s has no license file", m.name)
	}
	return out.String(), nil
}

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReleaseRejectsInvalidInput(t *testing.T) {
	for _, version := range []string{"", "v1.0.0", "1.0", "01.0.0", "1.0.0 -X main.other=1", "1.0.0-", "1.0.0/../x"} {
		if err := release(context.Background(), version, t.TempDir()); err == nil || !strings.Contains(err.Error(), "invalid version") {
			t.Errorf("release(%q) = %v, want an invalid version", version, err)
		}
	}
	for _, version := range []string{"1.0.0", "1.0.0-rc.1", "10.20.30"} {
		if !versionPattern.MatchString(version) {
			t.Errorf("%q is refused", version)
		}
	}
	out := t.TempDir()
	write(t, filepath.Join(out, "old"), "x")
	if err := release(context.Background(), "1.0.0", out); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Errorf("release over old files = %v, want an error", err)
	}
}

func TestArchiveIsReproducible(t *testing.T) {
	modified := time.Unix(1_800_000_000, 0)
	files := []file{{"LICENSE", []byte("text"), 0o644}, {"entitybase", []byte("binary"), 0o755}}
	first, err := archive("base", modified, files)
	if err != nil {
		t.Fatal(err)
	}
	second, err := archive("base", modified, files)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Error("two archives of the same files differ")
	}
	unzipped, err := gzip.NewReader(bytes.NewReader(first))
	if err != nil {
		t.Fatal(err)
	}
	r := tar.NewReader(unzipped)
	for _, want := range files {
		header, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		if header.Name != "base/"+want.name || header.Mode != want.mode || !header.ModTime.Equal(modified) || !bytes.Equal(data, want.data) {
			t.Errorf("entry = %+v %q, want %+v", header, data, want)
		}
	}
	if _, err := r.Next(); err != io.EOF {
		t.Errorf("after the last entry = %v, want EOF", err)
	}
}

func TestAbsoluteLinks(t *testing.T) {
	const base = "https://github.com/sandrolain/entitybase/blob/v1.0.0/"
	for _, test := range []struct{ dir, input, want string }{
		{".", `[a](docs/a.md#b) [c](https://example.com) [d](#e)`, `[a](` + base + `docs/a.md#b) [c](https://example.com) [d](#e)`},
		{".", `<img src="ui/x.svg"> srcset="ui/y.svg"`, `<img src="` + base + `ui/x.svg"> srcset="` + base + `ui/y.svg"`},
		{".", `[a](examples/README.md) [l](LICENSE)`, `[a](examples/README.md) [l](LICENSE)`},
		{"examples/notes", `[a](../README.md#run) [b](entities/n.json) [c](../../docs/a.md#b)`, `[a](../README.md#run) [b](entities/n.json) [c](` + base + `docs/a.md#b)`},
	} {
		if got := string(absoluteLinks([]byte(test.input), test.dir, "1.0.0", inArchive)); got != test.want {
			t.Errorf("got  %s\nwant %s", got, test.want)
		}
	}
}

func TestExampleFiles(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	files, err := exampleFiles(context.Background(), "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range files {
		found = found || f.name == "examples/notes/entities/notes.json"
		if strings.Contains(string(f.data), "](../../docs") {
			t.Errorf("%s links to a page that is not in the archive", f.name)
		}
	}
	if !found {
		t.Error("the notes example is missing")
	}
}

func TestModuleLicenses(t *testing.T) {
	root := t.TempDir()
	used := filepath.Join(root, "a", "b")
	for _, dir := range []string{used, filepath.Join(root, "unused")} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(used, "LICENSE"), "nested grant")
	write(t, filepath.Join(root, "unused", "LICENSE"), "unused grant")
	write(t, filepath.Join(root, "NOTICE"), "notice")
	write(t, filepath.Join(root, "license.go"), "package x")
	m := module{name: "example.com/m v1.0.0", root: root, packages: []string{used}}
	if _, err := moduleLicenses(m); err == nil || !strings.Contains(err.Error(), "example.com/m v1.0.0 has no license") {
		t.Fatalf("without a license = %v, want an error naming the module", err)
	}
	write(t, filepath.Join(root, "LICENSE.txt"), "main grant")
	text, err := moduleLicenses(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"main grant", "nested grant", "--- a/b/LICENSE ---", "notice"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing from %s", want, text)
		}
	}
	for _, unwanted := range []string{"unused grant", "package x"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("%q must not appear in %s", unwanted, text)
		}
	}
}

func TestListModules(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	modules, err := listModules(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range modules {
		found = found || strings.HasPrefix(m.name, "modernc.org/sqlite ")
		if _, err := moduleLicenses(m); err != nil {
			t.Error(err)
		}
	}
	if !found {
		t.Error("modernc.org/sqlite is missing")
	}
}

func write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseNotes(t *testing.T) {
	const changelog = "# Changelog\n\n## 1.1.0 - unreleased\n\nNew.\n\n### Part\n\n- a\n\n## 1.0.0 - 2027-01-31\n\nFirst.\n\n## 0.9.0 - 2027-01-01\n"
	for _, test := range []struct{ version, want, err string }{
		{"1.0.0", "First.\n", ""},
		{"1.1.0-rc.1", "This is a test version of 1.1.0. Do not use it for data you care about.\n\nNew.\n\n### Part\n\n- a\n", ""},
		{"1.1.0", "", "needs its release date"},
		{"1.0.1", "", "no section for 1.0.1"},
		{"0.9.0", "", "no section for 0.9.0"},
	} {
		got, err := releaseNotes(changelog, test.version)
		if got != test.want || (err == nil) != (test.err == "") || (err != nil && !strings.Contains(err.Error(), test.err)) {
			t.Errorf("releaseNotes(%s) = %q, %v; want %q, %q", test.version, got, err, test.want, test.err)
		}
	}
}

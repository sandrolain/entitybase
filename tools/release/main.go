// Command release builds the files published with a version: one archive for
// each platform, with the licenses of the bundled libraries, and SHA256SUMS.
// The same commit and tools always produce identical files.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	command     = "./cmd/entitybase"
	repository  = "https://github.com/sandrolain/entitybase"
	consoleDist = "internal/adminui/dist"
)

var (
	platforms      = []string{"darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64"}
	versionPattern = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z]+(\.[0-9A-Za-z]+)*)?$`)
	relativeLink   = regexp.MustCompile(`(\]\(|src="|srcset=")([^)"]+)`)
)

type file struct {
	name string
	data []byte
	mode int64
}

func main() {
	version := flag.String("version", "", "version to build, such as 1.0.0 or 1.0.0-rc.1")
	out := flag.String("out", "dist", "output directory; it must be empty or missing")
	licenses := flag.String("licenses", "", "only write the third-party licenses to this file")
	notes := flag.String("notes", "", "only write the changelog section of the version to this file")
	flag.Parse()
	ctx := context.Background()
	var err error
	if *notes != "" {
		err = writeNotes(*version, *notes)
	} else if *licenses != "" {
		var text []byte
		if text, err = thirdPartyLicenses(ctx); err == nil {
			err = os.WriteFile(*licenses, text, 0o644) // #nosec G306 -- public license texts
		}
	} else {
		err = release(ctx, *version, *out)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

func checkVersion(version string) error {
	if !versionPattern.MatchString(version) {
		return fmt.Errorf("invalid version %q: use a number such as 1.0.0, without v", version)
	}
	return nil
}

func release(ctx context.Context, version, out string) error {
	if err := checkVersion(version); err != nil {
		return err
	}
	entries, err := os.ReadDir(out)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s is not empty", out)
	}
	if err := os.MkdirAll(out, 0o750); err != nil {
		return err
	}
	modified, err := commitTime(ctx)
	if err != nil {
		return err
	}
	licenses, err := thirdPartyLicenses(ctx)
	if err != nil {
		return err
	}
	license, err := os.ReadFile("LICENSE")
	if err != nil {
		return err
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		return err
	}
	examples, err := exampleFiles(ctx, version)
	if err != nil {
		return err
	}
	var sums strings.Builder
	for _, platform := range platforms {
		binary, err := build(ctx, platform, version)
		if err != nil {
			return err
		}
		base := "entitybase_" + version + "_" + strings.ReplaceAll(platform, "/", "_")
		data, err := archive(base, modified, append([]file{
			{"LICENSE", license, 0o644},
			{"README.md", absoluteLinks(readme, ".", version, inArchive), 0o644},
			{"THIRD_PARTY_LICENSES.txt", licenses, 0o644},
			{"entitybase", binary, 0o755},
		}, examples...))
		if err != nil {
			return err
		}
		name := base + ".tar.gz"
		if err := os.WriteFile(filepath.Join(out, name), data, 0o644); err != nil { // #nosec G306 -- published file
			return err
		}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(data), name)
		fmt.Printf("%s (%.1f MB)\n", name, float64(len(data))/1e6)
	}
	return os.WriteFile(filepath.Join(out, "SHA256SUMS"), []byte(sums.String()), 0o644) // #nosec G306 -- published file
}

func build(ctx context.Context, platform, version string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "entitybase-release-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	target := filepath.Join(dir, "entitybase")
	system, arch, _ := strings.Cut(platform, "/")
	// #nosec G204 -- fixed command; the version is checked by release.
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-ldflags", "-s -w -X main.version="+version, "-o", target, command)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+system, "GOARCH="+arch)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("build %s: %w", platform, err)
	}
	return os.ReadFile(target) // #nosec G304 -- file created above
}

// archive packs files under the directory base, without anything that depends
// on the computer: owners, times and order are fixed.
func archive(base string, modified time.Time, files []file) ([]byte, error) {
	var out bytes.Buffer
	zipped, err := gzip.NewWriterLevel(&out, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	w := tar.NewWriter(zipped)
	for _, f := range files {
		header := &tar.Header{Name: path.Join(base, f.name), Mode: f.mode, Size: int64(len(f.data)), ModTime: modified, Format: tar.FormatUSTAR}
		if err := w.WriteHeader(header); err != nil {
			return nil, err
		}
		if _, err := w.Write(f.data); err != nil {
			return nil, err
		}
	}
	if err := errors.Join(w.Close(), zipped.Close()); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// exampleFiles returns the examples in the repository, ignoring other files
// that may be in the directory.
func exampleFiles(ctx context.Context, version string) ([]file, error) {
	list, err := output(ctx, nil, "git", "ls-files", "examples")
	if err != nil {
		return nil, err
	}
	var files []file
	for name := range strings.Lines(list) {
		name = strings.TrimSpace(name)
		data, err := os.ReadFile(name) // #nosec G304 -- file of the repository
		if err != nil {
			return nil, err
		}
		if path.Ext(name) == ".md" {
			data = absoluteLinks(data, path.Dir(name), version, inArchive)
		}
		files = append(files, file{name, data, 0o644})
	}
	if len(files) == 0 {
		return nil, errors.New("no examples found")
	}
	return files, nil
}

func inArchive(name string) bool {
	return name == "LICENSE" || name == "README.md" || strings.HasPrefix(name, "examples/")
}

// absoluteLinks points the relative links of a page in directory dir to the
// repository, except those to files that keep reports as available.
func absoluteLinks(page []byte, dir, version string, keep func(string) bool) []byte {
	return relativeLink.ReplaceAllFunc(page, func(match []byte) []byte {
		parts := relativeLink.FindSubmatch(match)
		target := string(parts[2])
		if strings.Contains(target, "://") || strings.HasPrefix(target, "#") {
			return match
		}
		target, anchor, anchored := strings.Cut(target, "#")
		target = path.Join(dir, target)
		if keep(target) {
			return match
		}
		if anchored {
			target += "#" + anchor
		}
		return []byte(string(parts[1]) + repository + "/blob/v" + version + "/" + target)
	})
}

func commitTime(ctx context.Context) (time.Time, error) {
	out, err := output(ctx, nil, "git", "log", "-1", "--format=%ct")
	if err != nil {
		return time.Time{}, err
	}
	seconds, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(seconds, 0).UTC(), nil
}

func output(ctx context.Context, env []string, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...) // #nosec G204 -- only fixed commands
	cmd.Env = append(os.Environ(), env...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w", name, args[0], err)
	}
	return string(out), nil
}

func writeAll(w io.Writer, parts ...string) {
	for _, part := range parts {
		_, _ = io.WriteString(w, part)
	}
}

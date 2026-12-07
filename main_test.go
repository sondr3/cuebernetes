package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

var update = flag.Bool("update", false, "update golden files")

func TestParseFile(t *testing.T) {
	tests := []struct {
		name string
		file string
	}{
		{
			name: "named fields",
			file: "testdata/apps/podinfo.cue",
		},
		{
			name: "named fields with multiple imports",
			file: "testdata/infrastructure/controllers/cert-manager.cue",
		},
		{
			name: "unnamed namespace",
			file: "testdata/infrastructure/controllers/cert-manager-files/cert-manager-namespace.cue",
		},
		{
			name: "unnamed repo",
			file: "testdata/infrastructure/controllers/cert-manager-files/cert-manager-repo.cue",
		},
		{
			name: "unnamed helm release",
			file: "testdata/infrastructure/controllers/cert-manager-files/cert-manager-helm.cue",
		},
		{
			name: "infrastructure kustomization",
			file: "testdata/clusters/infrastructure.cue",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := Handler{Manifests: make(map[string][]Manifest)}
			err := h.parseFile(tt.file)
			if err != nil {
				t.Fatalf("parseFile(%s) returned error: %v", tt.file, err)
			}

			manifests, ok := h.Manifests[tt.file]
			if !ok {
				t.Fatalf("no manifests found for %s", tt.file)
			}

			got := StringifyManifests(tt.file, manifests)
			golden := strings.TrimSuffix(tt.file, filepath.Ext(tt.file)) + ".golden"

			if *update {
				if err := os.WriteFile(golden, []byte(got), 0644); err != nil {
					t.Fatalf("failed to update golden file: %v", err)
				}
			}

			expected, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("failed to read golden file %s (run with -update to create): %v", golden, err)
			}

			if got != string(expected) {
				t.Errorf("output mismatch for %s\n--- got ---\n%s\n--- want ---\n%s", tt.file, got, string(expected))
			}
		})
	}
}

func TestFindCueFiles(t *testing.T) {
	files, err := findCueFiles("testdata/apps")
	if err != nil {
		t.Fatalf("findCueFiles returned error: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("expected 1 file, got %d: %v", len(files), files)
	}
	if files[0] != "testdata/apps/podinfo.cue" {
		t.Errorf("expected testdata/apps/podinfo.cue, got %s", files[0])
	}
}

func TestFindCueFilesRecursive(t *testing.T) {
	files, err := findCueFiles("testdata")
	if err != nil {
		t.Fatalf("findCueFiles returned error: %v", err)
	}
	if len(files) != 6 {
		t.Fatalf("expected 6 files, got %d: %v", len(files), files)
	}
}

func TestFindCueFilesNonexistent(t *testing.T) {
	_, err := findCueFiles("nonexistent")
	if err == nil {
		t.Fatal("expected error for nonexistent path")
	}
}

func TestWalkDirIgnores(t *testing.T) {
	tests := []struct {
		name    string
		entry   string
		isDir   bool
		wantErr error
	}{
		{"hidden dir", ".git", true, filepath.SkipDir},
		{"cue.mod", "cue.mod", true, filepath.SkipDir},
		{"normal dir", "src", true, nil},
		{"normal file", "main.go", false, nil},
		{"dot current", ".", true, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entry := fakeDirEntry{name: tt.entry, isDir: tt.isDir}
			got := walkDirIgnores(entry)
			if got != tt.wantErr {
				t.Errorf("walkDirIgnores(%q) = %v, want %v", tt.entry, got, tt.wantErr)
			}
		})
	}
}

type fakeDirEntry struct {
	name  string
	isDir bool
}

func (f fakeDirEntry) Name() string               { return f.name }
func (f fakeDirEntry) IsDir() bool                { return f.isDir }
func (f fakeDirEntry) Type() fs.FileMode          { return 0 }
func (f fakeDirEntry) Info() (fs.FileInfo, error) { return nil, nil }

func TestParseFileError(t *testing.T) {
	h := Handler{Manifests: make(map[string][]Manifest)}
	err := h.parseFile("nonexistent.cue")
	if err == nil {
		t.Fatal("expected error for nonexistent file")
	}
}

func TestWrite(t *testing.T) {
	h := Handler{Manifests: map[string][]Manifest{
		"test.cue": {
			{Name: "ns", Value: []byte("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: test\n")},
			{Name: "repo", Value: []byte("apiVersion: source.toolkit.fluxcd.io/v1\nkind: OCIRepository\n")},
		},
	}}

	dir := t.TempDir()
	out := filepath.Join(dir, "output")

	err := h.Write(out, false)
	if err != nil {
		t.Fatalf("Write returned error: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(out, "test.yaml"))
	if err != nil {
		t.Fatalf("failed to read output file: %v", err)
	}
	if !strings.Contains(string(content), "apiVersion: v1") {
		t.Error("output missing first manifest")
	}
	if !strings.Contains(string(content), "kind: OCIRepository") {
		t.Error("output missing second manifest")
	}
}

func TestWriteSplit(t *testing.T) {
	h := Handler{Manifests: map[string][]Manifest{
		"test.cue": {
			{Name: "ns", Value: []byte("apiVersion: v1\nkind: Namespace\n")},
			{Name: "repo", Value: []byte("apiVersion: source.toolkit.fluxcd.io/v1\nkind: OCIRepository\n")},
		},
	}}

	dir := t.TempDir()
	out := filepath.Join(dir, "output")

	err := h.Write(out, true)
	if err != nil {
		t.Fatalf("Write returned error: %v", err)
	}

	if _, err := os.Stat(filepath.Join(out, "test-ns.yaml")); err != nil {
		t.Errorf("split file test-ns.yaml not found: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "test-repo.yaml")); err != nil {
		t.Errorf("split file test-repo.yaml not found: %v", err)
	}
}

func TestWriteNestedOutputDir(t *testing.T) {
	h := Handler{Manifests: map[string][]Manifest{
		"test.cue": {
			{Name: "ns", Value: []byte("apiVersion: v1\nkind: Namespace\n")},
		},
	}}

	dir := t.TempDir()
	out := filepath.Join(dir, "nested", "deep", "path")

	err := h.Write(out, false)
	if err != nil {
		t.Fatalf("Write with nested output dir returned error: %v", err)
	}

	if _, err := os.Stat(filepath.Join(out, "test.yaml")); err != nil {
		t.Errorf("output file not found: %v", err)
	}
}

func TestCheck(t *testing.T) {
	h := Handler{Manifests: map[string][]Manifest{
		"test.cue": {
			{Name: "ns", Value: []byte("apiVersion: v1\nkind: Namespace\n")},
			{Name: "repo", Value: []byte("apiVersion: source.toolkit.fluxcd.io/v1\nkind: OCIRepository\n")},
		},
	}}

	dir := t.TempDir()
	out := filepath.Join(dir, "output")

	if err := h.Check(out, false); err == nil {
		t.Error("expected error when output files are missing")
	}

	if err := h.Write(out, false); err != nil {
		t.Fatalf("Write returned error: %v", err)
	}
	if err := h.Check(out, false); err != nil {
		t.Errorf("Check returned error for up to date files: %v", err)
	}

	if err := os.WriteFile(filepath.Join(out, "test.yaml"), []byte("stale\n"), 0644); err != nil {
		t.Fatalf("failed to modify output file: %v", err)
	}
	err := h.Check(out, false)
	if err == nil {
		t.Fatal("expected error when output file is out of date")
	}
	if !strings.Contains(err.Error(), "test.yaml: out of date") {
		t.Errorf("error missing stale file, got: %v", err)
	}
}

func TestCheckSplit(t *testing.T) {
	h := Handler{Manifests: map[string][]Manifest{
		"test.cue": {
			{Name: "ns", Value: []byte("apiVersion: v1\nkind: Namespace\n")},
			{Name: "repo", Value: []byte("apiVersion: source.toolkit.fluxcd.io/v1\nkind: OCIRepository\n")},
		},
	}}

	dir := t.TempDir()
	out := filepath.Join(dir, "output")

	if err := h.Write(out, true); err != nil {
		t.Fatalf("Write returned error: %v", err)
	}
	if err := h.Check(out, true); err != nil {
		t.Errorf("Check returned error for up to date files: %v", err)
	}

	if err := os.Remove(filepath.Join(out, "test-repo.yaml")); err != nil {
		t.Fatalf("failed to remove output file: %v", err)
	}
	err := h.Check(out, true)
	if err == nil {
		t.Fatal("expected error when a split file is missing")
	}
	if !strings.Contains(err.Error(), "test-repo.yaml: missing") {
		t.Errorf("error missing removed file, got: %v", err)
	}
}

func writeCue(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write %s: %v", path, err)
	}
}

func TestParseFilePreservesTabsInStrings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tabs.cue")
	writeCue(t, file, `package kube

cm: {apiVersion: "v1", kind: "ConfigMap", metadata: name: "c", data: {
	single: "a\tb"
	multi:  "line1\n\tindented\nline3"
}}
`)

	h := Handler{Manifests: make(map[string][]Manifest)}
	if err := h.parseFile(file); err != nil {
		t.Fatalf("parseFile returned error: %v", err)
	}
	manifests := h.Manifests[file]
	if len(manifests) != 1 {
		t.Fatalf("expected 1 manifest, got %d", len(manifests))
	}

	var got struct {
		Data map[string]string `json:"data"`
	}
	if err := yaml.Unmarshal(manifests[0].Value, &got); err != nil {
		t.Fatalf("output is not valid YAML: %v\n%s", err, manifests[0].Value)
	}
	if got.Data["single"] != "a\tb" {
		t.Errorf("single = %q, want %q", got.Data["single"], "a\tb")
	}
	if want := "line1\n\tindented\nline3"; got.Data["multi"] != want {
		t.Errorf("multi = %q, want %q", got.Data["multi"], want)
	}
}

func TestParseFileQuotedLabel(t *testing.T) {
	file := filepath.Join(t.TempDir(), "quoted.cue")
	writeCue(t, file, `package kube

"my-app": {apiVersion: "v1", kind: "Namespace", metadata: name: "a"}
`)

	h := Handler{Manifests: make(map[string][]Manifest)}
	if err := h.parseFile(file); err != nil {
		t.Fatalf("parseFile returned error: %v", err)
	}
	manifests := h.Manifests[file]
	if len(manifests) != 1 {
		t.Fatalf("expected 1 manifest, got %d", len(manifests))
	}
	if manifests[0].Name != "my-app" {
		t.Errorf("Name = %q, want %q", manifests[0].Name, "my-app")
	}
}

func TestFindCueFilesHiddenRoot(t *testing.T) {
	dir := t.TempDir()
	hidden := filepath.Join(dir, ".hidden")
	writeCue(t, filepath.Join(hidden, "a.cue"), "package kube\n")
	writeCue(t, filepath.Join(hidden, ".nested", "b.cue"), "package kube\n")
	writeCue(t, filepath.Join(dir, "sub", "c.cue"), "package kube\n")

	// A hidden directory given explicitly is walked, but hidden directories
	// below it are still skipped.
	files, err := findCueFiles(hidden)
	if err != nil {
		t.Fatalf("findCueFiles returned error: %v", err)
	}
	if len(files) != 1 || files[0] != filepath.Join(hidden, "a.cue") {
		t.Errorf("expected only a.cue, got %v", files)
	}

	// ".." as the root must not be treated as a hidden directory.
	t.Chdir(filepath.Join(dir, "sub"))
	files, err = findCueFiles("..")
	if err != nil {
		t.Fatalf("findCueFiles returned error: %v", err)
	}
	if len(files) != 1 || files[0] != filepath.Join("..", "sub", "c.cue") {
		t.Errorf("expected only ../sub/c.cue, got %v", files)
	}
}

func TestRunNoCueFiles(t *testing.T) {
	if err := run(t.TempDir(), "_yaml", "print", false, true); err == nil {
		t.Fatal("expected error when no CUE files are found")
	}
}

func TestStringifyManifests(t *testing.T) {
	manifests := []Manifest{
		{Name: "ns", Value: []byte("apiVersion: v1\nkind: Namespace\n")},
		{Name: "repo", Value: []byte("apiVersion: source.toolkit.fluxcd.io/v1\nkind: OCIRepository\n")},
	}

	got := StringifyManifests("test.cue", manifests)

	if !strings.HasPrefix(got, "# DO NOT EDIT -- generated from test.cue\n") {
		t.Errorf("missing header comment")
	}
	if !strings.Contains(got, "---\n") {
		t.Errorf("missing separator between manifests")
	}
	if !strings.Contains(got, "apiVersion: v1") {
		t.Errorf("missing first manifest")
	}
	if !strings.Contains(got, "kind: OCIRepository") {
		t.Errorf("missing second manifest")
	}
}

func nsHandler(root string, files ...string) *Handler {
	h := &Handler{Root: root, Manifests: make(map[string][]Manifest)}
	for _, file := range files {
		h.Manifests[file] = []Manifest{{Name: "ns", Value: []byte("apiVersion: v1\nkind: Namespace\n")}}
	}
	return h
}

func outputPaths(t *testing.T, h *Handler, out string, split bool) []string {
	t.Helper()
	outputs, err := h.outputFiles(out, split)
	if err != nil {
		t.Fatalf("outputFiles returned error: %v", err)
	}
	var paths []string
	for _, output := range outputs {
		paths = append(paths, output.Path)
	}
	return paths
}

func TestOutputFilesPaths(t *testing.T) {
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	writeCue(t, filepath.Join(work, "apps", "a.cue"), "package kube\n")
	writeCue(t, filepath.Join(dir, "other", "apps", "b.cue"), "package kube\n")
	t.Chdir(work)
	// Resolve symlinks (e.g. /tmp on macOS) so absolute paths match the cwd.
	work, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		root string
		file string
		want string
	}{
		{"relative inside cwd", "apps", filepath.Join("apps", "a.cue"), filepath.Join("_yaml", "apps", "a.yaml")},
		{"absolute inside cwd", filepath.Join(work, "apps"), filepath.Join(work, "apps", "a.cue"), filepath.Join("_yaml", "apps", "a.yaml")},
		{"directory outside cwd", filepath.Join("..", "other"), filepath.Join("..", "other", "apps", "b.cue"), filepath.Join("_yaml", "apps", "b.yaml")},
		{"file outside cwd", filepath.Join("..", "other", "apps", "b.cue"), filepath.Join("..", "other", "apps", "b.cue"), filepath.Join("_yaml", "b.yaml")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := outputPaths(t, nsHandler(tt.root, tt.file), "_yaml", false)
			if len(got) != 1 || got[0] != tt.want {
				t.Errorf("got %v, want [%s]", got, tt.want)
			}
		})
	}
}

func TestOrphans(t *testing.T) {
	t.Chdir(t.TempDir())
	writeCue(t, filepath.Join("apps", "a.cue"), "package kube\n")
	writeCue(t, filepath.Join("apps", "b.cue"), "package kube\n")
	writeCue(t, filepath.Join("infra", "c.cue"), "package kube\n")

	a, b, c := filepath.Join("apps", "a.cue"), filepath.Join("apps", "b.cue"), filepath.Join("infra", "c.cue")
	if err := nsHandler("apps", a, b).Write("_yaml", false); err != nil {
		t.Fatalf("Write returned error: %v", err)
	}
	if err := nsHandler("infra", c).Write("_yaml", false); err != nil {
		t.Fatalf("Write returned error: %v", err)
	}
	// A hand-written file in the output directory must never be touched.
	manual := filepath.Join("_yaml", "apps", "manual.yaml")
	if err := os.WriteFile(manual, []byte("kind: Namespace\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// b.cue is gone: its output is orphaned.
	h := nsHandler("apps", a)
	if err := h.Check("_yaml", false); err == nil {
		t.Fatal("expected Check to report the orphaned file")
	} else if want := filepath.Join("_yaml", "apps", "b.yaml") + ": orphaned"; !strings.Contains(err.Error(), want) {
		t.Errorf("error missing %q, got: %v", want, err)
	} else if strings.Contains(err.Error(), "manual.yaml") || strings.Contains(err.Error(), "c.yaml") {
		t.Errorf("unrelated files reported: %v", err)
	}

	if err := h.Write("_yaml", false); err != nil {
		t.Fatalf("Write returned error: %v", err)
	}
	if _, err := os.Stat(filepath.Join("_yaml", "apps", "b.yaml")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("orphaned file was not removed: %v", err)
	}
	for _, keep := range []string{manual, filepath.Join("_yaml", "apps", "a.yaml"), filepath.Join("_yaml", "infra", "c.yaml")} {
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("%s should have been kept: %v", keep, err)
		}
	}
	if err := h.Check("_yaml", false); err != nil {
		t.Errorf("Check returned error after pruning: %v", err)
	}
}

func TestOrphansSingleFileAndSplit(t *testing.T) {
	t.Chdir(t.TempDir())
	a, ab := filepath.Join("apps", "a.cue"), filepath.Join("apps", "a-b.cue")
	writeCue(t, a, "package kube\n")
	writeCue(t, ab, "package kube\n")

	if err := nsHandler("apps", a, ab).Write("_yaml", true); err != nil {
		t.Fatalf("Write returned error: %v", err)
	}

	// Switching a single file from split to combined output only prunes that
	// file's split output, not its neighbours'.
	h := nsHandler(a, a)
	if err := h.Check("_yaml", false); err == nil {
		t.Fatal("expected Check to report stale split output")
	}
	if err := h.Write("_yaml", false); err != nil {
		t.Fatalf("Write returned error: %v", err)
	}
	if _, err := os.Stat(filepath.Join("_yaml", "apps", "a-ns.yaml")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stale split file was not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join("_yaml", "apps", "a-b-ns.yaml")); err != nil {
		t.Errorf("neighbouring output should have been kept: %v", err)
	}
}

func TestParseFileNested(t *testing.T) {
	file := filepath.Join(t.TempDir(), "nested.cue")
	writeCue(t, file, `package kube

top: {apiVersion: "v1", kind: "Namespace", metadata: name: "top"}
objects: {
	ns: {apiVersion: "v1", kind: "Namespace", metadata: name: "nested"}
	deep: "my-cm": {apiVersion: "v1", kind: "ConfigMap", metadata: name: "deep"}
}
list: [
	{apiVersion: "v1", kind: "Namespace", metadata: name: "first"},
	{apiVersion: "v1", kind: "Namespace", metadata: name: "second"},
]
// Manifest-like structs inside a manifest are part of it, not their own.
release: {apiVersion: "helm.toolkit.fluxcd.io/v2", kind: "HelmRelease", spec: chartRef: {apiVersion: "v1", kind: "OCIRepository"}}
settings: {replicas: 3, name: string}
`)

	h := Handler{Manifests: make(map[string][]Manifest)}
	if err := h.parseFile(file); err != nil {
		t.Fatalf("parseFile returned error: %v", err)
	}
	var got []string
	for _, m := range h.Manifests[file] {
		got = append(got, m.Name)
	}
	want := []string{"top", "objects-ns", "objects-deep-my-cm", "list-0", "list-1", "release"}
	if !slices.Equal(got, want) {
		t.Errorf("manifests = %v, want %v", got, want)
	}
}

func TestParseFileNestedError(t *testing.T) {
	file := filepath.Join(t.TempDir(), "broken.cue")
	writeCue(t, file, `package kube

objects: ns: {apiVersion: "v1", kind: "Namespace", metadata: name: string}
`)

	h := Handler{Manifests: make(map[string][]Manifest)}
	err := h.parseFile(file)
	if err == nil {
		t.Fatal("expected error for non-concrete nested manifest")
	}
	if !strings.Contains(err.Error(), "objects-ns") {
		t.Errorf("error should name the manifest, got: %v", err)
	}
}

func TestParseFileOutsideModule(t *testing.T) {
	file, err := filepath.Abs("testdata/apps/podinfo.cue")
	if err != nil {
		t.Fatal(err)
	}
	// The module is found from the file's directory, not the current one.
	t.Chdir(t.TempDir())

	h := Handler{Manifests: make(map[string][]Manifest)}
	if err := h.parseFile(file); err != nil {
		t.Fatalf("parseFile returned error: %v", err)
	}
	if got := len(h.Manifests[file]); got != 3 {
		t.Errorf("expected 3 manifests, got %d", got)
	}
}

func TestOutputEndsWithNewline(t *testing.T) {
	h := Handler{Manifests: make(map[string][]Manifest)}
	file := "testdata/apps/podinfo.cue"
	if err := h.parseFile(file); err != nil {
		t.Fatalf("parseFile returned error: %v", err)
	}
	for _, split := range []bool{false, true} {
		outputs, err := h.outputFiles("_yaml", split)
		if err != nil {
			t.Fatalf("outputFiles returned error: %v", err)
		}
		for _, output := range outputs {
			if !bytes.HasPrefix(output.Value, []byte(headerPrefix)) {
				t.Errorf("%s is missing the generated header", output.Path)
			}
			if !bytes.HasSuffix(output.Value, []byte("}\n")) || bytes.HasSuffix(output.Value, []byte("\n\n")) {
				t.Errorf("%s should end with exactly one newline", output.Path)
			}
		}
	}
	if got := h.Print(); !strings.HasSuffix(got, "}\n") || strings.Contains(got, "\n\n") {
		t.Errorf("Print output should have no blank lines and end with one newline")
	}
}

func TestSplitNakedManifest(t *testing.T) {
	file := "testdata/infrastructure/controllers/cert-manager-files/cert-manager-namespace.cue"
	h := &Handler{Manifests: make(map[string][]Manifest)}
	if err := h.parseFile(file); err != nil {
		t.Fatalf("parseFile returned error: %v", err)
	}
	got := outputPaths(t, h, "_yaml", true)
	want := filepath.Join("_yaml", "testdata/infrastructure/controllers/cert-manager-files/cert-manager-namespace.yaml")
	if len(got) != 1 || got[0] != want {
		t.Errorf("got %v, want [%s]", got, want)
	}
}

func TestSplitCollision(t *testing.T) {
	h := Handler{Manifests: map[string][]Manifest{
		"a.cue":   {{Name: "b-c", Value: []byte("{}")}},
		"a-b.cue": {{Name: "C", Value: []byte("{}")}},
	}}
	_, err := h.outputFiles("_yaml", true)
	if err == nil {
		t.Fatal("expected error for colliding split file names")
	}
	if !strings.Contains(err.Error(), filepath.Join("_yaml", "a-b-c.yaml")) {
		t.Errorf("error should name the colliding path, got: %v", err)
	}
	if _, err := h.outputFiles("_yaml", false); err != nil {
		t.Errorf("unexpected error without split: %v", err)
	}
}

func TestCheckFixHint(t *testing.T) {
	h := nsHandler("", "test.cue")
	out := filepath.Join(t.TempDir(), "output")
	err := h.Check(out, true)
	if err == nil {
		t.Fatal("expected error when output files are missing")
	}
	if want := "'--mode write --split --out " + out + "'"; !strings.Contains(err.Error(), want) {
		t.Errorf("error missing hint %q, got: %v", want, err)
	}
}

const (
	nsCue     = "package kube\n\nns: {apiVersion: \"v1\", kind: \"Namespace\", metadata: name: \"a\"}\n"
	cmCue     = "package kube\n\ncm: {apiVersion: \"v1\", kind: \"ConfigMap\", metadata: name: \"b\"}\n"
	brokenCue = "package kube\n\nns: {apiVersion: \"v1\", kind: \"Namespace\", metadata: name: string}\n"
)

// captureOutput runs fn and returns what it wrote to stdout and stderr.
func captureOutput(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()
	capture := func(target **os.File) func() string {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		orig := *target
		*target = w
		done := make(chan string)
		go func() {
			b, _ := io.ReadAll(r)
			done <- string(b)
		}()
		return func() string {
			*target = orig
			_ = w.Close()
			return <-done
		}
	}
	restoreOut, restoreErr := capture(&os.Stdout), capture(&os.Stderr)
	defer func() {
		stdout, stderr = restoreOut(), restoreErr()
	}()
	fn()
	return
}

// project creates a directory of CUE files and makes it the current one.
func project(t *testing.T, files map[string]string) {
	t.Helper()
	t.Chdir(t.TempDir())
	for name, content := range files {
		writeCue(t, name, content)
	}
}

func TestRunPrint(t *testing.T) {
	project(t, map[string]string{"apps/a.cue": nsCue, "apps/b.cue": cmCue})

	var err error
	stdout, _ := captureOutput(t, func() { err = run("apps", defaultOut, "print", false, false) })
	if err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	want := header(filepath.Join("apps", "a.cue")) + `{
  apiVersion: "v1",
  kind: "Namespace",
  metadata: {
    name: "a",
  },
}
---
` + header(filepath.Join("apps", "b.cue")) + `{
  apiVersion: "v1",
  kind: "ConfigMap",
  metadata: {
    name: "b",
  },
}
`
	if stdout != want {
		t.Errorf("unexpected output\n--- got ---\n%s\n--- want ---\n%s", stdout, want)
	}
	if _, err := os.Stat(defaultOut); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("print mode should not write files: %v", err)
	}
}

func TestRunWriteAndCheck(t *testing.T) {
	project(t, map[string]string{"apps/a.cue": nsCue, "apps/b.cue": cmCue})
	output := filepath.Join(defaultOut, "apps", "a.yaml")

	var err error
	captureOutput(t, func() { err = run("apps", defaultOut, "write", false, true) })
	if err == nil {
		t.Fatal("expected check to fail before anything is written")
	}
	if _, statErr := os.Stat(output); !errors.Is(statErr, fs.ErrNotExist) {
		t.Errorf("check must not write files even with mode write: %v", statErr)
	}

	stdout, _ := captureOutput(t, func() { err = run("apps", defaultOut, "write", false, false) })
	if err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	if !strings.Contains(stdout, "Wrote 2 file(s)") {
		t.Errorf("unexpected output: %q", stdout)
	}
	content, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("output file not written: %v", err)
	}
	if !strings.HasPrefix(string(content), header(filepath.Join("apps", "a.cue"))) {
		t.Errorf("output missing header: %q", content)
	}

	captureOutput(t, func() { err = run("apps", defaultOut, "print", false, true) })
	if err != nil {
		t.Errorf("check returned error for up to date files: %v", err)
	}

	// Changing a source makes its output stale.
	writeCue(t, filepath.Join("apps", "a.cue"), strings.Replace(nsCue, `"a"`, `"changed"`, 1))
	captureOutput(t, func() { err = run("apps", defaultOut, "print", false, true) })
	if err == nil || !strings.Contains(err.Error(), output+": out of date") {
		t.Errorf("expected %s to be out of date, got: %v", output, err)
	}
}

func TestRunSingleFile(t *testing.T) {
	project(t, map[string]string{"apps/a.cue": nsCue, "apps/b.cue": cmCue})

	var err error
	stdout, _ := captureOutput(t, func() { err = run(filepath.Join("apps", "b.cue"), defaultOut, "print", false, false) })
	if err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	if !strings.Contains(stdout, "ConfigMap") || strings.Contains(stdout, "Namespace") {
		t.Errorf("expected only b.cue to be printed, got:\n%s", stdout)
	}
}

func TestRunReportsAllErrors(t *testing.T) {
	project(t, map[string]string{
		"a.cue": brokenCue,
		"b.cue": "package kube\n\nns: {apiVersion: \"v1\", kind: \"Namespace\"} & {kind: \"Pod\"}\n",
		"c.cue": nsCue,
		"d.cue": "this is not cue {\n",
	})

	var err error
	stdout, _ := captureOutput(t, func() { err = run(".", defaultOut, "write", false, false) })
	if err == nil {
		t.Fatal("expected error")
	}
	for _, file := range []string{"a.cue", "b.cue", "d.cue"} {
		if !strings.Contains(err.Error(), file) {
			t.Errorf("error should mention %s, got: %v", file, err)
		}
	}
	if stdout != "" {
		t.Errorf("nothing should be printed on error, got: %q", stdout)
	}
	if _, err := os.Stat(defaultOut); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("nothing should be written when a file fails: %v", err)
	}
}

func TestRunWarnsAboutFilesWithoutManifests(t *testing.T) {
	project(t, map[string]string{"a.cue": nsCue, "settings.cue": "package kube\n\nreplicas: 3\n"})

	var err error
	_, stderr := captureOutput(t, func() { err = run(".", defaultOut, "print", false, false) })
	if err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	if !strings.Contains(stderr, "no manifests found in settings.cue") {
		t.Errorf("expected warning for settings.cue, got: %q", stderr)
	}
	if strings.Contains(stderr, "a.cue") {
		t.Errorf("unexpected warning for a.cue: %q", stderr)
	}
}

func TestRunNonexistentPath(t *testing.T) {
	project(t, nil)
	if err := run("missing", defaultOut, "print", false, false); err == nil {
		t.Fatal("expected error for nonexistent path")
	}
}

func TestCLI(t *testing.T) {
	project(t, map[string]string{"apps/a.cue": nsCue + "cm: {apiVersion: \"v1\", kind: \"ConfigMap\", metadata: name: \"b\"}\n"})
	cli := func(args ...string) (string, error) {
		var err error
		stdout, _ := captureOutput(t, func() {
			err = newApp().Run(context.Background(), append([]string{"cuebernetes"}, args...))
		})
		return stdout, err
	}

	// Defaults: print the current directory.
	stdout, err := cli()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasPrefix(stdout, header(filepath.Join("apps", "a.cue"))) {
		t.Errorf("unexpected default output: %q", stdout)
	}

	if _, err := cli("--mode", "bogus", "apps"); err == nil || !strings.Contains(err.Error(), "invalid mode") {
		t.Errorf("expected invalid mode error, got: %v", err)
	}

	if _, err := cli("-c", "-s", "-o", "gen", "apps"); err == nil || !strings.Contains(err.Error(), "--mode write --split --out gen") {
		t.Errorf("expected check to fail with a fix hint, got: %v", err)
	}
	if _, err := cli("-m", "write", "-s", "-o", "gen", "apps"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, name := range []string{"a-ns.yaml", "a-cm.yaml"} {
		if _, err := os.Stat(filepath.Join("gen", "apps", name)); err != nil {
			t.Errorf("expected %s to be written: %v", name, err)
		}
	}
	if _, err := cli("--check", "--split", "--out", "gen", "apps"); err != nil {
		t.Errorf("check returned error for up to date files: %v", err)
	}
	// The same sources checked without --split expect a different layout.
	if _, err := cli("--check", "--out", "gen", "apps"); err == nil {
		t.Error("expected check without --split to fail against split output")
	}
}

func TestParseFileNonConcrete(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{"named field", brokenCue},
		{"naked export", "package kube\n\napiVersion: \"v1\"\nkind: \"Namespace\"\nmetadata: name: string\n"},
		{"conflicting values", "package kube\n\nns: {apiVersion: \"v1\", kind: \"Namespace\"} & {kind: \"Pod\"}\n"},
		{"list element", "package kube\n\nlist: [{apiVersion: \"v1\", kind: \"Namespace\", metadata: name: string}]\n"},
		{"unresolved field", "package kube\n\n_base: {}\nvalue: _base.missing\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "broken.cue")
			writeCue(t, file, tt.content)

			h := Handler{Manifests: make(map[string][]Manifest)}
			err := h.parseFile(file)
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), file) {
				t.Errorf("error should name the file, got: %v", err)
			}
			if len(h.Manifests) != 0 {
				t.Errorf("no manifests should be collected, got %v", h.Manifests)
			}
		})
	}
}

func TestParseFileIgnoresNonManifests(t *testing.T) {
	file := filepath.Join(t.TempDir(), "mixed.cue")
	writeCue(t, file, `package kube

#Schema: {name: string}
_hidden: {apiVersion: "v1", kind: "Namespace", metadata: name: "hidden"}
settings: {replicas: 3, name: string, tags: ["a", "b"]}
onlyKind: {kind: "Namespace"}
ns: {apiVersion: "v1", kind: "Namespace", metadata: name: _hidden.metadata.name}
`)

	h := Handler{Manifests: make(map[string][]Manifest)}
	if err := h.parseFile(file); err != nil {
		t.Fatalf("parseFile returned error: %v", err)
	}
	manifests := h.Manifests[file]
	if len(manifests) != 1 || manifests[0].Name != "ns" {
		t.Fatalf("expected only ns, got %v", manifests)
	}
	if !strings.Contains(string(manifests[0].Value), `name: "hidden"`) {
		t.Errorf("hidden reference not resolved:\n%s", manifests[0].Value)
	}
}

func TestOutputRelOutsideRoot(t *testing.T) {
	dir := t.TempDir()
	writeCue(t, filepath.Join(dir, "root", "a.cue"), nsCue)
	writeCue(t, filepath.Join(dir, "elsewhere", "b.cue"), nsCue)
	t.Chdir(filepath.Join(dir, "root"))

	// A file that is neither below the current directory nor below the root
	// has no sensible place in the output directory.
	h := nsHandler(".", filepath.Join("..", "elsewhere", "b.cue"))
	if _, err := h.outputFiles(defaultOut, false); err == nil {
		t.Fatal("expected error for a file outside the root")
	}
}

func TestWriteAndCheckErrors(t *testing.T) {
	t.Chdir(t.TempDir())
	h := nsHandler("", "test.cue")

	// The output directory is an existing file.
	if err := os.WriteFile("blocked", nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := h.Write("blocked", false); err == nil {
		t.Error("expected Write to fail when the output directory is a file")
	}

	// An expected output file is a directory, so it cannot be read or written.
	if err := os.MkdirAll(filepath.Join("out", "test.yaml"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := h.Check("out", false); err == nil || strings.Contains(err.Error(), "not up to date") {
		t.Errorf("expected Check to return the read error, got: %v", err)
	}
	if err := h.Write("out", false); err == nil {
		t.Error("expected Write to fail when an output path is a directory")
	}
}

func TestBuildVersion(t *testing.T) {
	orig := version
	t.Cleanup(func() { version = orig })

	version = "1.2.3"
	if got := buildVersion(); got != "1.2.3" {
		t.Errorf("buildVersion() = %q, want the injected version", got)
	}
	version = "dev"
	if got := buildVersion(); got == "" {
		t.Error("buildVersion() should never be empty")
	}
}

package main

import (
	"bytes"

	"sigs.k8s.io/yaml/kyaml"
)
import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	"cuelang.org/go/cue/load"
	docs "github.com/urfave/cli-docs/v3"
	"github.com/urfave/cli/v3"
)

type Manifest struct {
	Name  string
	Value []byte
}

type Handler struct {
	// Root is the file or directory the manifests were collected from. An
	// empty Root means the current directory.
	Root      string
	Manifests map[string][]Manifest
}

const headerPrefix = "# DO NOT EDIT -- generated from "

func header(file string) string {
	return headerPrefix + file + "\n"
}

func walkDirIgnores(d fs.DirEntry) error {
	if d.IsDir() {
		if strings.HasPrefix(d.Name(), ".") && d.Name() != "." {
			return filepath.SkipDir
		} else if d.Name() == "cue.mod" {
			return filepath.SkipDir
		}
	}
	return nil
}

func findCueFiles(path string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// The ignore rules only apply below the root: an explicitly requested
		// path like ".." or ".github" must still be walked.
		if p != path {
			if err := walkDirIgnores(d); err != nil {
				return err
			}
		}
		if !d.IsDir() && filepath.Ext(p) == ".cue" {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

func isManifest(v cue.Value) (bool, error) {
	apiVersion := v.LookupPath(cue.ParsePath("apiVersion"))
	kind := v.LookupPath(cue.ParsePath("kind"))
	if apiVersion.Exists() && kind.Exists() {
		err := v.Validate(
			cue.All(),
			cue.Attributes(true),
			cue.Definitions(true),
			cue.InlineImports(true),
			cue.Concrete(true),
			cue.Final(),
			cue.DisallowCycles(true),
			cue.Hidden(true),
			cue.Optional(true),
		)
		if err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func handleYaml(value cue.Value) ([]byte, error) {
	encoder := kyaml.Encoder{Compact: false}
	return encoder.Marshal(value)
}

// collectManifests walks v and gathers every manifest in it, descending into
// structs and lists until a manifest is found. Nested manifests are named
// after their path, e.g. "objects-ns" or "list-0".
func collectManifests(v cue.Value, name string, manifests *[]Manifest) []error {
	ok, err := isManifest(v)
	if err != nil {
		return []error{fmt.Errorf("%s: %w", name, err)}
	}
	if ok {
		val, err := handleYaml(v)
		if err != nil {
			return []error{fmt.Errorf("%s: %w", name, err)}
		}
		*manifests = append(*manifests, Manifest{Name: name, Value: val})
		return nil
	}

	child := func(label string) string {
		if name == "" {
			return label
		}
		return name + "-" + label
	}

	var errs []error
	switch v.IncompleteKind() {
	case cue.StructKind:
		iter, err := v.Fields()
		if err != nil {
			return []error{fmt.Errorf("%s: %w", name, err)}
		}
		for iter.Next() {
			sel := iter.Selector()
			label := sel.String()
			if sel.LabelType() == cue.StringLabel {
				label = sel.Unquoted()
			}
			errs = append(errs, collectManifests(iter.Value(), child(label), manifests)...)
		}
	case cue.ListKind:
		iter, err := v.List()
		if err != nil {
			return []error{fmt.Errorf("%s: %w", name, err)}
		}
		for i := 0; iter.Next(); i++ {
			errs = append(errs, collectManifests(iter.Value(), child(fmt.Sprint(i)), manifests)...)
		}
	case cue.BottomKind:
		if err := v.Err(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	return errs
}

func (h *Handler) parseFile(file string) error {
	// Load relative to the file's own directory, so the CUE module is found
	// from where the file lives rather than from the current directory.
	ctx := cuecontext.New()
	instances := load.Instances([]string{filepath.Base(file)}, &load.Config{Dir: filepath.Dir(file)})
	values, err := ctx.BuildInstances(instances)
	if err != nil {
		return fmt.Errorf("building CUE instances for %s: %w", file, err)
	}

	var errs []error
	for _, value := range values {
		var manifests []Manifest
		ok, err := isManifest(value)
		switch {
		case err != nil:
			errs = append(errs, err)
		case ok:
			// A file that is a single manifest is named after the file.
			name := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
			errs = append(errs, collectManifests(value, name, &manifests)...)
		default:
			errs = append(errs, collectManifests(value, "", &manifests)...)
		}
		if len(manifests) > 0 {
			h.Manifests[file] = append(h.Manifests[file], manifests...)
		}
	}
	for i, err := range errs {
		errs[i] = fmt.Errorf("%s: %w", file, err)
	}
	return errors.Join(errs...)
}

func StringifyManifests(file string, manifests []Manifest) string {
	var b strings.Builder
	b.WriteString(header(file))
	for i, manifest := range manifests {
		b.Write(manifest.Value)
		if i != len(manifests)-1 {
			b.WriteString("\n---\n")
		}
	}
	return b.String()
}

func (h *Handler) sortedFiles() []string {
	files := make([]string, 0, len(h.Manifests))
	for file := range h.Manifests {
		files = append(files, file)
	}
	slices.Sort(files)
	return files
}

func (h *Handler) Print() string {
	var b strings.Builder
	files := h.sortedFiles()
	for i, file := range files {
		b.WriteString(StringifyManifests(file, h.Manifests[file]))
		if i != len(files)-1 {
			b.WriteString("\n---\n")
		}
	}
	return b.String()
}

type OutputFile struct {
	Path  string
	Value []byte
}

func (h *Handler) root() string {
	if h.Root == "" {
		return "."
	}
	return h.Root
}

// outputRel returns where path belongs below the output directory. Paths
// inside the current directory keep their position relative to it, so that
// writing to "." puts the output next to its source. Paths outside of it are
// placed relative to root instead, so they can never escape the output
// directory.
func outputRel(root, path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(cwd, abs); err == nil && filepath.IsLocal(rel) {
		return rel, nil
	}

	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		absRoot = filepath.Dir(absRoot)
	}
	rel, err := filepath.Rel(absRoot, abs)
	if err != nil {
		return "", err
	}
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s is not inside %s", path, root)
	}
	return rel, nil
}

func (h *Handler) outputFiles(out string, split bool) ([]OutputFile, error) {
	var outputs []OutputFile
	for _, file := range h.sortedFiles() {
		manifests := h.Manifests[file]
		rel, err := outputRel(h.root(), file)
		if err != nil {
			return nil, err
		}
		base := filepath.Join(out, strings.TrimSuffix(rel, filepath.Ext(rel)))
		if split {
			for _, manifest := range manifests {
				outputs = append(outputs, OutputFile{
					Path:  base + "-" + strings.ToLower(manifest.Name) + ".yaml",
					Value: append([]byte(header(file)), manifest.Value...),
				})
			}
		} else {
			outputs = append(outputs, OutputFile{
				Path:  base + ".yaml",
				Value: []byte(StringifyManifests(file, manifests)),
			})
		}
	}
	return outputs, nil
}

// generatedFrom reports which CUE file a YAML file was generated from, if it
// carries the generated header.
func generatedFrom(path string) (string, bool) {
	content, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	rest, ok := bytes.CutPrefix(content, []byte(headerPrefix))
	if !ok {
		return "", false
	}
	source, _, _ := bytes.Cut(rest, []byte("\n"))
	return string(source), true
}

// orphans finds previously generated files that the current sources no longer
// produce, e.g. after a CUE file or field was removed or renamed. Only files
// carrying the generated header, and generated from a source below Root, are
// considered.
func (h *Handler) orphans(out string, outputs []OutputFile) ([]string, error) {
	root := h.root()
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	single := !info.IsDir()

	rel, err := outputRel(root, root)
	if err != nil {
		return nil, err
	}
	scope := filepath.Join(out, rel)
	if single {
		scope = filepath.Dir(scope)
	}
	if _, err := os.Stat(scope); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}

	expected := make(map[string]bool, len(outputs))
	for _, output := range outputs {
		expected[filepath.Clean(output.Path)] = true
	}

	var orphans []string
	err = filepath.WalkDir(scope, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p == scope {
				return nil
			}
			if single {
				return filepath.SkipDir
			}
			return walkDirIgnores(d)
		}
		if filepath.Ext(p) != ".yaml" || expected[p] {
			return nil
		}
		source, ok := generatedFrom(p)
		if !ok {
			return nil
		}
		if single {
			if source != root {
				return nil
			}
		} else if r, err := filepath.Rel(root, source); err != nil || !filepath.IsLocal(r) {
			return nil
		}
		orphans = append(orphans, p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return orphans, nil
}

func (h *Handler) Write(out string, split bool) error {
	outputs, err := h.outputFiles(out, split)
	if err != nil {
		return err
	}
	orphans, err := h.orphans(out, outputs)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(out, 0755); err != nil {
		return err
	}
	for _, output := range outputs {
		if err := os.MkdirAll(filepath.Dir(output.Path), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(output.Path, output.Value, 0644); err != nil {
			return err
		}
	}
	for _, orphan := range orphans {
		if err := os.Remove(orphan); err != nil {
			return err
		}
		fmt.Printf("Removed orphaned file %s\n", orphan)
	}

	fmt.Printf("Wrote %d file(s)\n", len(outputs))
	return nil
}

func (h *Handler) Check(out string, split bool) error {
	outputs, err := h.outputFiles(out, split)
	if err != nil {
		return err
	}
	var stale []string
	for _, output := range outputs {
		existing, err := os.ReadFile(output.Path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			stale = append(stale, fmt.Sprintf("%s: missing", output.Path))
		case err != nil:
			return err
		case !bytes.Equal(existing, output.Value):
			stale = append(stale, fmt.Sprintf("%s: out of date", output.Path))
		}
	}
	orphans, err := h.orphans(out, outputs)
	if err != nil {
		return err
	}
	for _, orphan := range orphans {
		stale = append(stale, fmt.Sprintf("%s: orphaned", orphan))
	}
	if len(stale) > 0 {
		return fmt.Errorf("%d file(s) not up to date, rerun with '--mode write' to fix:\n%s", len(stale), strings.Join(stale, "\n"))
	}
	return nil
}

func run(path, out, mode string, split, check bool) error {
	files, err := findCueFiles(path)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("no CUE files found in %s", path)
	}
	handler := Handler{Root: path, Manifests: make(map[string][]Manifest)}
	var errs []error
	for _, file := range files {
		if err := handler.parseFile(file); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	for _, file := range files {
		if _, ok := handler.Manifests[file]; !ok {
			_, _ = fmt.Fprintf(os.Stderr, "warning: no manifests found in %s\n", file)
		}
	}
	if check {
		return handler.Check(out, split)
	}
	switch mode {
	case "print":
		fmt.Println(handler.Print())
	case "write":
		err := handler.Write(out, split)
		if err != nil {
			return err
		}
	}
	return nil
}

func main() {
	var path string
	var out string
	var mode string
	var split bool
	var check bool

	app := &cli.Command{
		Name:                  "cuebernetes",
		Usage:                 "Convert CUE Kubernetes manifests to YAML",
		Description:           "cuebernetes is a tool for converting Cue based k8s files to YAML",
		Version:               "0.1.0",
		EnableShellCompletion: true,
		Suggest:               true,

		Commands: []*cli.Command{
			{
				Name:   "man",
				Hidden: true,
				Action: func(ctx context.Context, cmd *cli.Command) error {
					man, err := docs.ToMan(cmd.Root())
					if err != nil {
						return err
					}
					fmt.Println(man)
					return nil
				},
			},
			{
				Name:   "markdown",
				Hidden: true,
				Action: func(ctx context.Context, cmd *cli.Command) error {
					man, err := docs.ToMarkdown(cmd.Root())
					if err != nil {
						return err
					}
					fmt.Println(man)
					return nil
				},
			},
		},
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:        "mode",
				Aliases:     []string{"m"},
				Usage:       `Which mode to use (print|write)`,
				Value:       "print",
				DefaultText: "print",
				Destination: &mode,
				Validator: func(s string) error {
					if s != "print" && s != "write" {
						return fmt.Errorf("invalid mode: %s, must be either 'print' or 'write'", s)
					}
					return nil
				},
			},
			&cli.StringFlag{
				Name:        "out",
				Aliases:     []string{"o"},
				Usage:       "Directory to output files to",
				Value:       "_yaml",
				DefaultText: "_yaml",
				Destination: &out,
			},
			&cli.BoolFlag{
				Name:        "split",
				Aliases:     []string{"s"},
				Usage:       `Split the file into multiple YAML files`,
				Destination: &split,
			},
			&cli.BoolFlag{
				Name:        "check",
				Aliases:     []string{"c"},
				Usage:       `Verify that the generated files are up to date without writing them`,
				Destination: &check,
			},
		},
		Arguments: []cli.Argument{
			&cli.StringArg{
				Name:        "path",
				UsageText:   `File or directory to convert`,
				Value:       ".",
				Destination: &path,
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return run(path, out, mode, split, check)
		},
	}

	if err := app.Run(context.Background(), os.Args); err != nil {
		log.Fatal(err)
	}
}

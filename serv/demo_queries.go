package serv

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dosco/graphjin/core/v4"
)

// Demo examples are supplied by the binary. Installed stores only resolve
// personal definitions and their imports through the owner's artifact rows.
func (s *graphjinService) demoDefinition(name string, fragment bool) (string, error) {
	if s == nil || s.fs == nil || s.hasConfigStore() || name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return "", errMissingAsset
	}
	dir := "/queries"
	if fragment {
		dir += "/fragments"
	}
	for _, ext := range []string{".gql", ".graphql"} {
		key := dir + "/" + name + ext
		if ok, err := s.fs.Exists(key); err != nil {
			return "", err
		} else if !ok {
			continue
		}
		b, err := resolveArtifactQuery(s.fs, key)
		return string(b), err
	}
	return "", errMissingAsset
}

func (s *graphjinService) demoQuery(name string) (*core.SavedQueryDetails, error) {
	q, err := s.demoDefinition(name, false)
	if err != nil {
		return nil, fmt.Errorf("saved query %q not found: %w", name, err)
	}
	ns, base := splitQualifiedArtifactName(name)
	d := &core.SavedQueryDetails{Name: base, Namespace: ns, Query: q, Operation: savedQueryOperation(q, nil)}
	key := "/queries/" + name + ".json"
	if ok, err := s.fs.Exists(key); err != nil {
		return nil, err
	} else if ok {
		v, err := s.fs.Get(key)
		if err != nil {
			return nil, err
		}
		if len(v) > 0 {
			if err = json.Unmarshal(v, &d.Variables); err != nil {
				return nil, err
			}
		}
	}
	return d, nil
}

func (s *graphjinService) demoFragment(name string) (*core.FragmentDetails, error) {
	q, err := s.demoDefinition(name, true)
	if err != nil {
		return nil, fmt.Errorf("fragment %q not found: %w", name, err)
	}
	ns, base := splitQualifiedArtifactName(name)
	return &core.FragmentDetails{Name: base, Namespace: ns, Definition: q, On: fragmentOnType(q)}, nil
}

func (s *graphjinService) demoNames(dir string) ([]string, error) {
	if s == nil || s.fs == nil || s.hasConfigStore() {
		return nil, nil
	}
	files, err := s.fs.List(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(files))
	for _, f := range files {
		if ext := filepath.Ext(f); ext == ".gql" || ext == ".graphql" {
			names = append(names, strings.TrimSuffix(f, ext))
		}
	}
	return names, nil
}
func (s *graphjinService) demoQueries() ([]core.SavedQueryInfo, error) {
	names, err := s.demoNames("/queries")
	if err != nil {
		return nil, err
	}
	var out []core.SavedQueryInfo
	for _, name := range names {
		if d, err := s.demoQuery(name); err == nil {
			out = append(out, core.SavedQueryInfo{Name: d.Name, Namespace: d.Namespace, Operation: d.Operation})
		}
	}
	return out, nil
}
func (s *graphjinService) demoFragments() ([]core.FragmentInfo, error) {
	names, err := s.demoNames("/queries/fragments")
	if err != nil {
		return nil, err
	}
	var out []core.FragmentInfo
	for _, name := range names {
		ns, base := splitQualifiedArtifactName(name)
		out = append(out, core.FragmentInfo{Name: base, Namespace: ns})
	}
	return out, nil
}

var importDirective = regexp.MustCompile(`(?m)#import \"(.+)\"`)

var ErrInvalidImportPath = fmt.Errorf("%w: invalid import path", errMissingAsset)

// resolveArtifactQuery reads a stored operation and resolves all imports.
func resolveArtifactQuery(fs assetStore, fname string) (gql []byte, err error) {
	var b bytes.Buffer

	ok, err := fs.Exists(fname)
	if !ok {
		err = errMissingAsset
	}
	if err != nil {
		return
	}

	if err = parseGQL(fs, fname, filepath.Dir(fname), &b, map[string]bool{}); err != nil {
		return
	}
	gql = b.Bytes()
	return
}

// parseGQL parses a stored operation and resolves all imports
func parseGQL(fs assetStore, fname, rootDir string, r *bytes.Buffer, active map[string]bool) (err error) {
	if active[fname] || len(active) >= 64 {
		return fmt.Errorf("recursive or too deeply nested import: %s", fname)
	}
	active[fname] = true
	defer delete(active, fname)
	b, err := fs.Get(fname)
	if err != nil {
		return err
	}
	s := bufio.NewScanner(bytes.NewReader(b))
	// The complete file is already in memory. A compact query or imported
	// fragment can exceed Scanner's default 64KiB token limit, so allow any
	// line in this file plus space for the terminating newline.
	s.Buffer(nil, len(b)+1)
	for s.Scan() {
		if r.Len()+len(s.Bytes()) > 16<<20 {
			return fmt.Errorf("expanded operation is too large")
		}
		m := importDirective.FindStringSubmatch(s.Text())
		if len(m) == 0 {
			r.Write(s.Bytes()) //nolint:errcheck
			r.Write([]byte("\n"))
			continue
		}

		incFile := m[1]
		if filepath.Ext(incFile) == "" {
			incFile += ".gql"
		}

		fn, err := resolveImportPath(rootDir, filepath.Dir(fname), incFile)
		if err != nil {
			return err
		}
		if err := parseGQL(fs, fn, rootDir, r, active); err != nil {
			return err
		}
	}
	return s.Err()
}

func resolveImportPath(rootDir, currentDir, incFile string) (string, error) {
	incFile = strings.TrimSpace(incFile)
	if incFile == "" || filepath.IsAbs(incFile) || strings.Contains(incFile, `\`) {
		return "", ErrInvalidImportPath
	}

	cleaned := filepath.Clean(incFile)
	if cleaned == "." || cleaned == ".." {
		return "", ErrInvalidImportPath
	}

	candidate := filepath.Join(currentDir, cleaned)
	rel, err := filepath.Rel(rootDir, candidate)
	if err != nil {
		return "", ErrInvalidImportPath
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", ErrInvalidImportPath
	}

	return candidate, nil
}

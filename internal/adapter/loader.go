package adapter

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Registry holds loaded built-in and custom publisher adapter manifests.
// It is immutable after LoadRegistry returns.
type Registry struct {
	byID     map[string]*Manifest
	byDomain map[string]*Manifest
}

// LoadRegistry loads built-in YAML manifests from builtinFS and overlays any
// custom *.yaml (or *.yml) manifests from customDir by manifest ID.
// A missing or empty customDir is ignored.
func LoadRegistry(builtinFS fs.FS, customDir string) (*Registry, error) {
	byID := make(map[string]*Manifest)

	if builtinFS != nil {
		if err := loadManifestsFromFS(builtinFS, ".", byID); err != nil {
			return nil, fmt.Errorf("load built-in adapters: %w", err)
		}
	}

	if strings.TrimSpace(customDir) != "" {
		entries, err := os.ReadDir(customDir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("read custom adapters dir %q: %w", customDir, err)
			}
		} else {
			for _, entry := range entries {
				if entry.IsDir() || !isYAMLFile(entry.Name()) {
					continue
				}
				fullPath := filepath.Join(customDir, entry.Name())
				data, err := os.ReadFile(fullPath)
				if err != nil {
					return nil, fmt.Errorf("read custom adapter %q: %w", fullPath, err)
				}
				m, err := parseManifest(data)
				if err != nil {
					return nil, fmt.Errorf("parse custom adapter %q: %w", fullPath, err)
				}
				byID[m.ID] = m
			}
		}
	}

	// Build domain index after overlays so replaced IDs do not leave stale domains.
	byDomain := make(map[string]*Manifest)
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		m := byID[id]
		for _, domain := range m.Domains {
			norm := normalizeDomain(domain)
			if norm != "" {
				byDomain[norm] = m
			}
		}
	}

	return &Registry{
		byID:     byID,
		byDomain: byDomain,
	}, nil
}

// Get returns the manifest with the given ID, if loaded.
func (r *Registry) Get(id string) (*Manifest, bool) {
	if r == nil {
		return nil, false
	}
	m, ok := r.byID[strings.TrimSpace(id)]
	return m, ok
}

// MatchDomain looks up the manifest matching domain after lowercasing and
// stripping a leading "www." prefix.
func (r *Registry) MatchDomain(domain string) (*Manifest, bool) {
	if r == nil {
		return nil, false
	}
	norm := normalizeDomain(domain)
	if norm == "" {
		return nil, false
	}
	m, ok := r.byDomain[norm]
	return m, ok
}

// All returns all loaded manifests sorted by ID ascending.
func (r *Registry) All() []*Manifest {
	if r == nil || len(r.byID) == 0 {
		return nil
	}
	out := make([]*Manifest, 0, len(r.byID))
	for _, m := range r.byID {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b *Manifest) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func loadManifestsFromFS(fsys fs.FS, dir string, dest map[string]*Manifest) error {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !isYAMLFile(entry.Name()) {
			continue
		}
		name := entry.Name()
		if dir != "." {
			name = dir + "/" + name
		}
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("read %q: %w", name, err)
		}
		m, err := parseManifest(data)
		if err != nil {
			return fmt.Errorf("parse %q: %w", name, err)
		}
		dest[m.ID] = m
	}
	return nil
}

func parseManifest(data []byte) (*Manifest, error) {
	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if m.SchemaVersion != 1 {
		return nil, fmt.Errorf("unsupported schema_version %d (want 1)", m.SchemaVersion)
	}
	m.ID = strings.TrimSpace(m.ID)
	if m.ID == "" {
		return nil, errors.New("manifest id is required")
	}
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" {
		return nil, fmt.Errorf("manifest %q name is required", m.ID)
	}
	if m.Defaults.Lean != "" {
		m.Defaults.Lean = strings.ToLower(strings.TrimSpace(m.Defaults.Lean))
		if !isValidLean(m.Defaults.Lean) {
			return nil, fmt.Errorf("manifest %q has invalid defaults.lean %q", m.ID, m.Defaults.Lean)
		}
	}
	if m.Defaults.Factuality != nil && (*m.Defaults.Factuality < 0.0 || *m.Defaults.Factuality > 1.0) {
		return nil, fmt.Errorf("manifest %q has out-of-range defaults.factuality %v", m.ID, *m.Defaults.Factuality)
	}
	return &m, nil
}

func isYAMLFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".yaml" || ext == ".yml"
}

func isRatingPackFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".yaml" || ext == ".yml" || ext == ".json"
}

func normalizeDomain(domain string) string {
	d := strings.ToLower(strings.TrimSpace(domain))
	d = strings.TrimSuffix(d, ".")
	d = strings.TrimPrefix(d, "www.")
	return d
}

func isValidLean(lean string) bool {
	switch lean {
	case "left", "lean_left", "center", "lean_right", "right", "unknown":
		return true
	default:
		return false
	}
}

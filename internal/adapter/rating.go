package adapter

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/newspaparr/newspaparr/internal/db"
	"gopkg.in/yaml.v3"
)

// ParseRatingPack parses a YAML or JSON rating pack payload and validates
// required metadata fields (pack_id, name, version).
func ParseRatingPack(data []byte) (*RatingPackManifest, error) {
	var pack RatingPackManifest
	if err := yaml.Unmarshal(data, &pack); err != nil {
		return nil, fmt.Errorf("decode rating pack: %w", err)
	}
	if pack.SchemaVersion == 0 {
		pack.SchemaVersion = 1
	} else if pack.SchemaVersion != 1 {
		return nil, fmt.Errorf("unsupported rating pack schema_version %d (want 1)", pack.SchemaVersion)
	}
	pack.PackID = strings.TrimSpace(pack.PackID)
	if pack.PackID == "" {
		return nil, errors.New("rating pack pack_id is required")
	}
	pack.Name = strings.TrimSpace(pack.Name)
	if pack.Name == "" {
		return nil, fmt.Errorf("rating pack %q name is required", pack.PackID)
	}
	pack.Version = strings.TrimSpace(pack.Version)
	if pack.Version == "" {
		return nil, fmt.Errorf("rating pack %q version is required", pack.PackID)
	}

	for i := range pack.Sources {
		entry := &pack.Sources[i]
		entry.Domain = normalizeDomain(entry.Domain)
		if entry.Domain == "" {
			return nil, fmt.Errorf("rating pack %q entry %d domain is required", pack.PackID, i)
		}
		if entry.Lean != "" {
			entry.Lean = strings.ToLower(strings.TrimSpace(entry.Lean))
			if !isValidLean(entry.Lean) {
				return nil, fmt.Errorf("rating pack %q entry %q has invalid lean %q", pack.PackID, entry.Domain, entry.Lean)
			}
		}
		if entry.Factuality != nil && (*entry.Factuality < 0.0 || *entry.Factuality > 1.0) {
			return nil, fmt.Errorf("rating pack %q entry %q has out-of-range factuality %v", pack.PackID, entry.Domain, *entry.Factuality)
		}
	}

	return &pack, nil
}

// LoadRatingPacks loads built-in packs from builtinFS and overlays custom
// *.yaml, *.yml, and *.json packs from customDir by pack_id.
// A missing or empty customDir is ignored. Returned packs are sorted by
// priority DESC, then pack_id ASC.
func LoadRatingPacks(builtinFS fs.FS, customDir string) ([]RatingPackManifest, error) {
	byID := make(map[string]RatingPackManifest)

	if builtinFS != nil {
		if err := loadRatingPacksFromFS(builtinFS, ".", byID); err != nil {
			return nil, fmt.Errorf("load built-in rating packs: %w", err)
		}
	}

	if strings.TrimSpace(customDir) != "" {
		entries, err := os.ReadDir(customDir)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("read custom rating packs dir %q: %w", customDir, err)
			}
		} else {
			for _, entry := range entries {
				if entry.IsDir() || !isRatingPackFile(entry.Name()) {
					continue
				}
				fullPath := filepath.Join(customDir, entry.Name())
				data, err := os.ReadFile(fullPath)
				if err != nil {
					return nil, fmt.Errorf("read custom rating pack %q: %w", fullPath, err)
				}
				pack, err := ParseRatingPack(data)
				if err != nil {
					return nil, fmt.Errorf("parse custom rating pack %q: %w", fullPath, err)
				}
				byID[pack.PackID] = *pack
			}
		}
	}

	packs := make([]RatingPackManifest, 0, len(byID))
	for _, pack := range byID {
		packs = append(packs, pack)
	}
	sortRatingPacks(packs)
	return packs, nil
}

func loadRatingPacksFromFS(fsys fs.FS, dir string, dest map[string]RatingPackManifest) error {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !isRatingPackFile(entry.Name()) {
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
		pack, err := ParseRatingPack(data)
		if err != nil {
			return fmt.Errorf("parse %q: %w", name, err)
		}
		dest[pack.PackID] = *pack
	}
	return nil
}

// ResolveRating computes effective metadata for source using field-by-field
// precedence: user_override > enabled rating packs (priority DESC) > adapter_default.
func ResolveRating(source db.Source, packs []RatingPackManifest, override *db.RatingOverride) ResolvedRating {
	normDomain := normalizeDomain(source.Domain)
	defaultLean := strings.ToLower(strings.TrimSpace(source.DefaultLean))
	if defaultLean == "" {
		defaultLean = "unknown"
	}

	res := ResolvedRating{
		SourceID:      source.ID,
		DisplayName:   source.DisplayName,
		Domain:        normDomain,
		Lean:          defaultLean,
		Factuality:    cloneFloat64(source.DefaultFactuality),
		Ownership:     cloneString(source.DefaultOwnership),
		FundingType:   cloneString(source.DefaultFunding),
		IsWireService: source.IsWireService,
		FieldSources: map[string]string{
			"lean":            "adapter_default",
			"factuality":      "adapter_default",
			"ownership":       "adapter_default",
			"funding_type":    "adapter_default",
			"is_wire_service": "adapter_default",
		},
	}

	enabled := make([]RatingPackManifest, 0, len(packs))
	for _, p := range packs {
		if p.IsEnabled() {
			enabled = append(enabled, p)
		}
	}
	sortRatingPacks(enabled)

	var leanSet, factualitySet, ownershipSet, fundingSet, wireSet bool
	for _, pack := range enabled {
		origin := "pack:" + pack.PackID
		for _, entry := range pack.Sources {
			if normalizeDomain(entry.Domain) != normDomain {
				continue
			}
			if res.DisplayName == "" && strings.TrimSpace(entry.DisplayName) != "" {
				res.DisplayName = strings.TrimSpace(entry.DisplayName)
			}
			if !leanSet && strings.TrimSpace(entry.Lean) != "" {
				res.Lean = strings.ToLower(strings.TrimSpace(entry.Lean))
				res.FieldSources["lean"] = origin
				leanSet = true
			}
			if !factualitySet && entry.Factuality != nil {
				res.Factuality = cloneFloat64(entry.Factuality)
				res.FieldSources["factuality"] = origin
				factualitySet = true
			}
			if !ownershipSet && entry.Ownership != nil && strings.TrimSpace(*entry.Ownership) != "" {
				res.Ownership = cloneString(entry.Ownership)
				res.FieldSources["ownership"] = origin
				ownershipSet = true
			}
			if !fundingSet && entry.FundingType != nil && strings.TrimSpace(*entry.FundingType) != "" {
				res.FundingType = cloneString(entry.FundingType)
				res.FieldSources["funding_type"] = origin
				fundingSet = true
			}
			if !wireSet && entry.IsWireService != nil {
				res.IsWireService = *entry.IsWireService
				res.FieldSources["is_wire_service"] = origin
				wireSet = true
			}
			break
		}
	}

	if override != nil {
		if override.Lean != nil && strings.TrimSpace(*override.Lean) != "" {
			res.Lean = strings.ToLower(strings.TrimSpace(*override.Lean))
			res.FieldSources["lean"] = "user_override"
		}
		if override.Factuality != nil {
			res.Factuality = cloneFloat64(override.Factuality)
			res.FieldSources["factuality"] = "user_override"
		}
		if override.Ownership != nil && strings.TrimSpace(*override.Ownership) != "" {
			res.Ownership = cloneString(override.Ownership)
			res.FieldSources["ownership"] = "user_override"
		}
		if override.FundingType != nil && strings.TrimSpace(*override.FundingType) != "" {
			res.FundingType = cloneString(override.FundingType)
			res.FieldSources["funding_type"] = "user_override"
		}
		if override.IsWireService != nil {
			res.IsWireService = *override.IsWireService
			res.FieldSources["is_wire_service"] = "user_override"
		}
	}

	return res
}

func sortRatingPacks(packs []RatingPackManifest) {
	slices.SortFunc(packs, func(a, b RatingPackManifest) int {
		if c := cmp.Compare(b.Priority, a.Priority); c != 0 {
			return c
		}
		return strings.Compare(a.PackID, b.PackID)
	})
}

func cloneFloat64(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneString(v *string) *string {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

package adapter_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/newspaparr/newspaparr/adapters"
	"github.com/newspaparr/newspaparr/internal/adapter"
	"github.com/newspaparr/newspaparr/internal/db"
	"github.com/newspaparr/newspaparr/ratingpacks"
)

func strPtr(s string) *string    { return &s }
func floatPtr(f float64) *float64 { return &f }
func boolPtr(b bool) *bool       { return &b }

func TestLoadBuiltinAdapters(t *testing.T) {
	reg, err := adapter.LoadRegistry(adapters.FS, filepath.Join(t.TempDir(), "missing"))
	if err != nil {
		t.Fatalf("LoadRegistry failed: %v", err)
	}

	all := reg.All()
	if len(all) != 3 {
		t.Fatalf("got %d adapters, want 3", len(all))
	}
	if all[0].ID != "apnews" || all[1].ID != "nyt" || all[2].ID != "reuters" {
		t.Fatalf("unexpected sorted adapter IDs: %s, %s, %s", all[0].ID, all[1].ID, all[2].ID)
	}

	ap, ok := reg.Get("apnews")
	if !ok {
		t.Fatal("missing apnews adapter")
	}
	if !ap.IsWireService {
		t.Error("expected apnews is_wire_service=true")
	}
	if len(ap.Feeds) == 0 || ap.Auth.Mode != "none" {
		t.Errorf("unexpected apnews config: feeds=%d auth.mode=%q", len(ap.Feeds), ap.Auth.Mode)
	}

	reuters, ok := reg.Get("reuters")
	if !ok {
		t.Fatal("missing reuters adapter")
	}
	if !reuters.IsWireService {
		t.Error("expected reuters is_wire_service=true")
	}
	if len(reuters.Feeds) == 0 || reuters.Auth.Mode != "none" {
		t.Errorf("unexpected reuters config: feeds=%d auth.mode=%q", len(reuters.Feeds), reuters.Auth.Mode)
	}

	nyt, ok := reg.Get("nyt")
	if !ok {
		t.Fatal("missing nyt adapter")
	}
	if nyt.IsWireService {
		t.Error("expected nyt is_wire_service=false")
	}
	if nyt.Auth.Mode != "on_demand_cookie" {
		t.Errorf("got nyt auth.mode=%q, want on_demand_cookie", nyt.Auth.Mode)
	}
	if nyt.Auth.AuthCookieVaultKey != "publisher.nyt.cookie" {
		t.Errorf("got nyt auth_cookie_vault_key=%q, want publisher.nyt.cookie", nyt.Auth.AuthCookieVaultKey)
	}
	if nyt.Extraction.BackgroundMode != "rss_and_metadata_only" {
		t.Errorf("got nyt background_mode=%q, want rss_and_metadata_only", nyt.Extraction.BackgroundMode)
	}
	if len(nyt.Feeds) != 3 {
		t.Errorf("got %d nyt feeds, want 3", len(nyt.Feeds))
	}
}

func TestCustomAdapterOverlayAndDomainMatching(t *testing.T) {
	customDir := t.TempDir()
	overlay := `
schema_version: 1
id: apnews
name: AP Custom Override
domains:
  - custom-ap.example.org
is_wire_service: true
rate_limit:
  requests_per_minute: 3
auth:
  mode: none
`
	if err := os.WriteFile(filepath.Join(customDir, "apnews.yaml"), []byte(overlay), 0o600); err != nil {
		t.Fatalf("write overlay: %v", err)
	}

	extra := `
schema_version: 1
id: local-daily
name: Local Daily
domains:
  - WWW.LocalDaily.Test
is_wire_service: false
`
	if err := os.WriteFile(filepath.Join(customDir, "local-daily.yaml"), []byte(extra), 0o600); err != nil {
		t.Fatalf("write extra adapter: %v", err)
	}

	reg, err := adapter.LoadRegistry(adapters.FS, customDir)
	if err != nil {
		t.Fatalf("LoadRegistry with overlay failed: %v", err)
	}

	ap, ok := reg.Get("apnews")
	if !ok {
		t.Fatal("missing overridden apnews adapter")
	}
	if ap.Name != "AP Custom Override" {
		t.Errorf("got overridden name %q, want %q", ap.Name, "AP Custom Override")
	}
	if ap.RateLimit.RequestsPerMinute != 3 {
		t.Errorf("got rate limit %d, want 3", ap.RateLimit.RequestsPerMinute)
	}

	// Stale domain from replaced built-in manifest must not linger.
	if _, ok := reg.MatchDomain("apnews.com"); ok {
		t.Error("expected replaced apnews.com domain mapping to be removed")
	}
	if m, ok := reg.MatchDomain("www.custom-ap.example.org"); !ok || m.ID != "apnews" {
		t.Errorf("expected www.custom-ap.example.org to match apnews, got ok=%v m=%v", ok, m)
	}
	if m, ok := reg.MatchDomain("WWW.NYTimes.COM"); !ok || m.ID != "nyt" {
		t.Errorf("expected WWW.NYTimes.COM to match nyt, got ok=%v m=%v", ok, m)
	}
	if m, ok := reg.MatchDomain("localdaily.test"); !ok || m.ID != "local-daily" {
		t.Errorf("expected localdaily.test to match local-daily, got ok=%v m=%v", ok, m)
	}
	if _, ok := reg.MatchDomain("unknown.example.com"); ok {
		t.Error("did not expect unknown.example.com to match")
	}
}

func TestLoadBuiltinRatingPacksAndParseFormats(t *testing.T) {
	packs, err := adapter.LoadRatingPacks(ratingpacks.FS, filepath.Join(t.TempDir(), "missing"))
	if err != nil {
		t.Fatalf("LoadRatingPacks failed: %v", err)
	}
	if len(packs) != 1 {
		t.Fatalf("got %d packs, want 1", len(packs))
	}
	if packs[0].PackID != "clean-room-starter" || packs[0].License != "CC0-1.0" {
		t.Fatalf("unexpected starter pack: id=%q license=%q", packs[0].PackID, packs[0].License)
	}
	if len(packs[0].Sources) < 3 {
		t.Fatalf("got %d starter pack entries, want >= 3", len(packs[0].Sources))
	}

	yamlPack := []byte(`
schema_version: 1
pack_id: yaml-pack
name: YAML Pack
version: "2026.2"
priority: 20
sources:
  - domain: WWW.Example.Org
    lean: lean_left
    factuality: 0.8
`)
	yp, err := adapter.ParseRatingPack(yamlPack)
	if err != nil {
		t.Fatalf("ParseRatingPack YAML failed: %v", err)
	}
	if yp.PackID != "yaml-pack" || yp.Sources[0].Domain != "example.org" {
		t.Errorf("unexpected YAML pack parse: %+v", yp)
	}

	jsonPack := []byte(`{
		"schema_version": 1,
		"pack_id": "json-pack",
		"name": "JSON Pack",
		"version": "1.0.0",
		"priority": 30,
		"sources": [
			{"domain": "www.example.org", "lean": "center", "factuality": 0.9, "is_wire_service": true}
		]
	}`)
	jp, err := adapter.ParseRatingPack(jsonPack)
	if err != nil {
		t.Fatalf("ParseRatingPack JSON failed: %v", err)
	}
	if jp.PackID != "json-pack" || jp.Priority != 30 || jp.Sources[0].Domain != "example.org" {
		t.Errorf("unexpected JSON pack parse: %+v", jp)
	}

	// Required metadata validation.
	cases := []struct {
		name string
		data string
	}{
		{"missing pack_id", `{"name":"A","version":"1"}`},
		{"missing name", `{"pack_id":"a","version":"1"}`},
		{"missing version", `{"pack_id":"a","name":"A"}`},
		{"bad schema_version", `{"schema_version":2,"pack_id":"a","name":"A","version":"1"}`},
		{"bad lean", `{"pack_id":"a","name":"A","version":"1","sources":[{"domain":"a.test","lean":"extreme"}]}`},
		{"bad factuality", `{"pack_id":"a","name":"A","version":"1","sources":[{"domain":"a.test","factuality":1.5}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := adapter.ParseRatingPack([]byte(tc.data)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestLoadRatingPacksCustomOverlay(t *testing.T) {
	customDir := t.TempDir()
	customJSON := `{"schema_version":1,"pack_id":"high-pack","name":"High","version":"1.0","priority":50,"sources":[{"domain":"apnews.com","factuality":0.95}]}`
	if err := os.WriteFile(filepath.Join(customDir, "high.json"), []byte(customJSON), 0o600); err != nil {
		t.Fatalf("write custom json pack: %v", err)
	}

	packs, err := adapter.LoadRatingPacks(ratingpacks.FS, customDir)
	if err != nil {
		t.Fatalf("LoadRatingPacks with overlay failed: %v", err)
	}
	if len(packs) != 2 {
		t.Fatalf("got %d packs, want 2", len(packs))
	}
	if packs[0].PackID != "high-pack" || packs[1].PackID != "clean-room-starter" {
		t.Fatalf("unexpected priority sort order: %s, %s", packs[0].PackID, packs[1].PackID)
	}
}

func TestResolveRatingPrecedence(t *testing.T) {
	src := db.Source{
		ID:                "example-id",
		DisplayName:       "Example News",
		Domain:            "WWW.Example.ORG",
		IsWireService:     false,
		DefaultLean:       "unknown",
		DefaultFactuality: floatPtr(0.50),
		DefaultOwnership:  strPtr("Adapter Owner"),
		DefaultFunding:    strPtr("private"),
	}

	lowPack := adapter.RatingPackManifest{
		SchemaVersion: 1,
		PackID:        "low",
		Name:          "Low",
		Version:       "1",
		Priority:      10,
		Sources: []adapter.RatingPackEntry{
			{
				Domain:      "example.org",
				Lean:        "center",
				Factuality:  floatPtr(0.70),
				Ownership:   strPtr("Low Owner"),
				FundingType: strPtr("nonprofit"),
			},
		},
	}

	highPack := adapter.RatingPackManifest{
		SchemaVersion: 1,
		PackID:        "high",
		Name:          "High",
		Version:       "1",
		Priority:      50,
		Sources: []adapter.RatingPackEntry{
			{
				Domain:        "www.example.org",
				Lean:          "lean_right",
				IsWireService: boolPtr(true),
			},
		},
	}

	disabledPack := adapter.RatingPackManifest{
		SchemaVersion: 1,
		PackID:        "disabled",
		Name:          "Disabled",
		Version:       "1",
		Priority:      100,
		Enabled:       boolPtr(false),
		Sources: []adapter.RatingPackEntry{
			{
				Domain:     "example.org",
				Lean:       "left",
				Factuality: floatPtr(0.10),
				Ownership:  strPtr("Disabled Owner"),
			},
		},
	}

	override := &db.RatingOverride{
		UserID:   "u1",
		SourceID: "example-id",
		Lean:     strPtr("lean_left"),
	}

	// Pass packs unsorted to confirm ResolveRating sorts by priority DESC.
	got := adapter.ResolveRating(src, []adapter.RatingPackManifest{lowPack, disabledPack, highPack}, override)

	if got.Domain != "example.org" {
		t.Errorf("got domain %q, want example.org", got.Domain)
	}
	if got.Lean != "lean_left" || got.FieldSources["lean"] != "user_override" {
		t.Errorf("got lean=%q origin=%q, want lean_left/user_override", got.Lean, got.FieldSources["lean"])
	}
	if got.Factuality == nil || *got.Factuality != 0.70 || got.FieldSources["factuality"] != "pack:low" {
		t.Errorf("got factuality=%v origin=%q, want 0.70/pack:low", got.Factuality, got.FieldSources["factuality"])
	}
	if got.Ownership == nil || *got.Ownership != "Low Owner" || got.FieldSources["ownership"] != "pack:low" {
		t.Errorf("got ownership=%v origin=%q, want Low Owner/pack:low", got.Ownership, got.FieldSources["ownership"])
	}
	if got.FundingType == nil || *got.FundingType != "nonprofit" || got.FieldSources["funding_type"] != "pack:low" {
		t.Errorf("got funding_type=%v origin=%q, want nonprofit/pack:low", got.FundingType, got.FieldSources["funding_type"])
	}
	if !got.IsWireService || got.FieldSources["is_wire_service"] != "pack:high" {
		t.Errorf("got is_wire_service=%v origin=%q, want true/pack:high", got.IsWireService, got.FieldSources["is_wire_service"])
	}

	// Without override, high pack supplies lean and low pack supplies ownership/factuality/funding.
	gotNoOverride := adapter.ResolveRating(src, []adapter.RatingPackManifest{lowPack, disabledPack, highPack}, nil)
	if gotNoOverride.Lean != "lean_right" || gotNoOverride.FieldSources["lean"] != "pack:high" {
		t.Errorf("got lean=%q origin=%q, want lean_right/pack:high", gotNoOverride.Lean, gotNoOverride.FieldSources["lean"])
	}

	// Without packs or override, all fields trace back to adapter_default.
	gotDefault := adapter.ResolveRating(src, nil, nil)
	if gotDefault.Lean != "unknown" || gotDefault.FieldSources["lean"] != "adapter_default" {
		t.Errorf("got default lean=%q origin=%q, want unknown/adapter_default", gotDefault.Lean, gotDefault.FieldSources["lean"])
	}
	if gotDefault.Ownership == nil || *gotDefault.Ownership != "Adapter Owner" || gotDefault.FieldSources["ownership"] != "adapter_default" {
		t.Errorf("got default ownership=%v origin=%q, want Adapter Owner/adapter_default", gotDefault.Ownership, gotDefault.FieldSources["ownership"])
	}
}

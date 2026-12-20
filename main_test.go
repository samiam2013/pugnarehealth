package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestSlugify(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"Zepbound", "zepbound"},
		{"Dexcom G7", "dexcom-g7"},
		{"Libre 3 Plus", "libre-3-plus"},
		{"CeQur Simplicity", "cequr-simplicity"},
		{"Omnipod 5", "omnipod-5"},
		{"  Multi   Space--Name!  ", "multi-space-name"},
		{"", ""},
	}

	for _, tc := range tests {
		if got := slugify(tc.input); got != tc.want {
			t.Errorf("slugify(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestCatalogUniqueSlugs(t *testing.T) {
	products, err := getCatalog()
	if err != nil {
		t.Fatalf("getCatalog() failed: %v", err)
	}
	if len(products) == 0 {
		t.Fatal("expected non-empty catalog")
	}

	seen := make(map[string]string, len(products))
	for _, p := range products {
		if err := p.Validate(); err != nil {
			t.Errorf("product %q failed validation: %v", p.BrandName, err)
		}
		slug := slugify(p.BrandName)
		if slug == "" {
			t.Errorf("product %q produced empty slug", p.BrandName)
		}
		if prev, exists := seen[slug]; exists {
			t.Errorf("duplicate slug %q for %q and %q", slug, prev, p.BrandName)
		}
		seen[slug] = p.BrandName
	}
}

func TestRenderIndexUXFeatures(t *testing.T) {
	products, err := getCatalog()
	if err != nil {
		t.Fatalf("getCatalog() failed: %v", err)
	}

	var buf bytes.Buffer
	if err := renderIndexToWriter(products, &buf); err != nil {
		t.Fatalf("renderIndexToWriter() failed: %v", err)
	}
	html := buf.String()

	requiredSnippets := []string{
		`id="search-input"`,
		`id="search-clear"`,
		`id="eligibility-filters"`,
		`data-eligibility="private"`,
		`data-eligibility="government"`,
		`data-eligibility="cash"`,
		`id="drug-count"`,
		`id="results-summary"`,
		`aria-live="polite"`,
		`id="zepbound"`,
		`id="dexcom-g7"`,
		`id="libre-3-plus"`,
		`data-slug="zepbound"`,
		`data-ingredient-name="Semaglutide"`,
		`data-private="true"`,
		`data-government="true"`,
		`data-cash="true"`,
		// Full untruncated Ozempic criterion (>60 chars) must appear verbatim
		`Household income that qualifies. Visit the NeedyMeds website, which lists the current Federal Poverty Level guidelines`,
		// Full untruncated Admelog/Lantus criterion (>60 chars) must appear verbatim
		`Annual household income at or below 400% of the Federal Poverty Level`,
	}

	for _, snippet := range requiredSnippets {
		if !strings.Contains(html, snippet) {
			t.Errorf("rendered HTML missing expected snippet: %s", snippet)
		}
	}

	// Ensure truncated tooltip pattern from old implementation is gone
	if strings.Contains(html, `<li title="`) {
		t.Error("rendered HTML still contains hover-only title attributes on criteria list items")
	}
}

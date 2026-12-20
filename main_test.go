package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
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

func TestColorClassEnumMatchesCSS(t *testing.T) {
	cssBytes, err := os.ReadFile("public/styles.css")
	if err != nil {
		t.Fatalf("failed reading public/styles.css: %v", err)
	}

	re := regexp.MustCompile(`\.(gradient-[a-z]+)\b`)
	matches := re.FindAllStringSubmatch(string(cssBytes), -1)
	cssClasses := []string{}
	for _, m := range matches {
		if !slices.Contains(cssClasses, m[1]) {
			cssClasses = append(cssClasses, m[1])
		}
	}
	slices.Sort(cssClasses)

	enumClasses := append([]string(nil), []string(colorClassEnum)...)
	slices.Sort(enumClasses)

	if !slices.Equal(cssClasses, enumClasses) {
		t.Fatalf("colorClassEnum does not match public/styles.css .gradient-* classes:\n  enum: %v\n  css:  %v", enumClasses, cssClasses)
	}
}

func TestProductColorClassValidation(t *testing.T) {
	validProduct := product{
		IngredientName: "TestIngredient",
		BrandName:      "TestBrand",
		MedicineType:   "GLP-1",
		AdminRoute:     "Oral Tablet",
		DoseFrequency:  "Once daily",
		SkipFDALabel:   true,
		ColorClass:     "gradient-blue",
		Savings: []savingsInfo{
			{
				Type:        "Copay Discount Card",
				Description: "Save up to $25/month",
				Link:        "https://example.com/savings",
			},
		},
	}

	if err := validProduct.Validate(); err != nil {
		t.Fatalf("expected valid product to pass validation, got: %v", err)
	}

	invalidCases := []string{"", "blue", "gradient-not-a-color"}
	for _, color := range invalidCases {
		p := validProduct
		p.ColorClass = color
		if err := p.Validate(); err == nil {
			t.Errorf("expected Validate() to fail for invalid color_class %q", color)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestCheckCatalogLinks(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			status := http.StatusOK
			switch r.URL.Path {
			case "/ok-head":
				status = http.StatusOK
			case "/head-405-get-ok":
				if r.Method == http.MethodHead {
					status = http.StatusMethodNotAllowed
				}
			case "/waf-403":
				status = http.StatusForbidden
			case "/missing-404":
				status = http.StatusNotFound
			}
			return &http.Response{
				StatusCode: status,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     make(http.Header),
				Request:    r,
			}, nil
		}),
	}
	baseURL := "https://example.test"

	passingProducts := []product{
		{
			BrandName:    "MedA",
			FDALabelFile: baseURL + "/ok-head",
			Savings: []savingsInfo{
				{Link: baseURL + "/head-405-get-ok"},
				{Link: baseURL + "/waf-403"},
			},
		},
		{
			BrandName: "MedB",
			Savings: []savingsInfo{
				// Duplicate URL to verify deduplication merges brand names
				{Link: baseURL + "/head-405-get-ok"},
			},
		},
	}

	results, err := checkCatalogLinksWithClient(context.Background(), passingProducts, client, 0)
	if err != nil {
		t.Fatalf("expected passing catalog links, got error: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 deduplicated link results, got %d", len(results))
	}

	var sawWarning, sawDedup bool
	for _, r := range results {
		if strings.HasSuffix(r.Target.URL, "/waf-403") && r.Warning != "" {
			sawWarning = true
		}
		if strings.HasSuffix(r.Target.URL, "/head-405-get-ok") && slices.Equal(r.Target.Products, []string{"MedA", "MedB"}) {
			sawDedup = true
		}
	}
	if !sawWarning {
		t.Error("expected warning for 403 on savings link")
	}
	if !sawDedup {
		t.Error("expected deduplicated URL to include both MedA and MedB")
	}

	// 404 on savings link must fail
	failingSavings := []product{
		{
			BrandName: "BrokenSavings",
			Savings:   []savingsInfo{{Link: baseURL + "/missing-404"}},
		},
	}
	if _, err := checkCatalogLinksWithClient(context.Background(), failingSavings, client, 0); err == nil {
		t.Error("expected 404 savings link to fail")
	}

	// 403 on FDA label PDF must fail hard (no WAF grace for FDA PDFs)
	failingFDA := []product{
		{
			BrandName:    "BrokenFDA",
			FDALabelFile: baseURL + "/waf-403",
		},
	}
	if _, err := checkCatalogLinksWithClient(context.Background(), failingFDA, client, 0); err == nil {
		t.Error("expected 403 on FDA label URL to fail")
	}
}

func TestBuildLabelReportAndMarkdown(t *testing.T) {
	checkedAt := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)

	clean := buildLabelReport([]product{
		{BrandName: "Ozempic", SourceFile: "catalog/ozempic.json"},
	}, checkedAt)
	if clean.HasIssues {
		t.Error("expected clean report to have HasIssues=false")
	}
	if clean.CheckedAt != "2026-12-19" {
		t.Errorf("CheckedAt = %q, want 2026-12-19", clean.CheckedAt)
	}

	flagged := buildLabelReport([]product{
		{
			BrandName:           "Zepbound",
			SourceFile:          "catalog/zepbound.json",
			FDALabelFile:        "https://www.accessdata.fda.gov/drugsatfda_docs/label/2025/217806s001lbl.pdf",
			FDALabelUpdated:     "2025-01-10",
			FDALabelNeedsUpdate: true,
			LatestFDALabelDate:  "2026-12-15",
			LatestFDALabelFile:  "https://www.accessdata.fda.gov/drugsatfda_docs/label/2026/217806s048s066lbl.pdf",
		},
		{
			BrandName:               "MysteryDrug",
			SourceFile:              "catalog/mystery.json",
			FDALabelFile:            "https://www.accessdata.fda.gov/drugsatfda_docs/label/2025/999999s000lbl.pdf",
			FDALabelRecencyNotFound: true,
			FDAApplicationNum:       "999999",
		},
	}, checkedAt)

	if !flagged.HasIssues {
		t.Fatal("expected flagged report to have HasIssues=true")
	}
	md := flagged.IssueMarkdown()
	for _, want := range []string{
		"2026-12-19",
		"Outdated FDA Labels (1)",
		"Zepbound",
		"`catalog/zepbound.json`",
		"2026-12-15",
		"https://www.accessdata.fda.gov/drugsatfda_docs/label/2026/217806s048s066lbl.pdf",
		"Unable to Check via Drugs@FDA (1)",
		"MysteryDrug",
		"`999999`",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("IssueMarkdown() missing expected text %q:\n%s", want, md)
		}
	}
}

func TestRenderFooterFreshnessAndFeedback(t *testing.T) {
	products, err := getCatalog()
	if err != nil {
		t.Fatalf("getCatalog() failed: %v", err)
	}
	checkedAt := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	var checkedBuf bytes.Buffer
	if err := renderIndexWithOptions(products, renderOptions{CheckedAt: checkedAt, FDAChecked: true}, &checkedBuf); err != nil {
		t.Fatalf("renderIndexWithOptions(FDAChecked=true) failed: %v", err)
	}
	checkedHTML := checkedBuf.String()
	if !strings.Contains(checkedHTML, `FDA labels last checked <time datetime="2026-12-19">Dec 19, 2026</time>`) {
		t.Error("rendered HTML missing FDA labels last checked date in footer")
	}
	if !strings.Contains(checkedHTML, `https://github.com/samiam2013/pugnarehealth/issues/new/choose`) {
		t.Error("rendered HTML missing GitHub Issues feedback link in footer")
	}

	var skippedBuf bytes.Buffer
	if err := renderIndexWithOptions(products, renderOptions{CheckedAt: checkedAt, FDAChecked: false}, &skippedBuf); err != nil {
		t.Fatalf("renderIndexWithOptions(FDAChecked=false) failed: %v", err)
	}
	if !strings.Contains(skippedBuf.String(), `Last built <time datetime="2026-12-19">Dec 19, 2026</time>`) {
		t.Error("rendered HTML missing Last built date when FDA check is skipped")
	}
}

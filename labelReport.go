package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

type outdatedLabelEntry struct {
	BrandName           string `json:"brand_name"`
	CatalogFile         string `json:"catalog_file"`
	CurrentLabelURL     string `json:"current_label_url"`
	CurrentLabelUpdated string `json:"current_label_updated"`
	LatestLabelURL      string `json:"latest_label_url"`
	LatestLabelDate     string `json:"latest_label_date"`
}

type notFoundLabelEntry struct {
	BrandName         string `json:"brand_name"`
	CatalogFile       string `json:"catalog_file"`
	CurrentLabelURL   string `json:"current_label_url"`
	ApplicationNumber string `json:"application_number"`
}

type labelReport struct {
	CheckedAt string               `json:"checked_at"`
	HasIssues bool                 `json:"has_issues"`
	Outdated  []outdatedLabelEntry `json:"outdated"`
	NotFound  []notFoundLabelEntry `json:"not_found"`
}

func buildLabelReport(products []product, checkedAt time.Time) labelReport {
	report := labelReport{
		CheckedAt: checkedAt.UTC().Format("2006-01-02"),
		Outdated:  []outdatedLabelEntry{},
		NotFound:  []notFoundLabelEntry{},
	}

	for _, p := range products {
		if p.FDALabelNeedsUpdate {
			report.Outdated = append(report.Outdated, outdatedLabelEntry{
				BrandName:           p.BrandName,
				CatalogFile:         p.SourceFile,
				CurrentLabelURL:     p.FDALabelFile,
				CurrentLabelUpdated: p.FDALabelUpdated,
				LatestLabelURL:      p.LatestFDALabelFile,
				LatestLabelDate:     p.LatestFDALabelDate,
			})
		}
		if p.FDALabelRecencyNotFound {
			report.NotFound = append(report.NotFound, notFoundLabelEntry{
				BrandName:         p.BrandName,
				CatalogFile:       p.SourceFile,
				CurrentLabelURL:   p.FDALabelFile,
				ApplicationNumber: p.FDAApplicationNum,
			})
		}
	}

	slices.SortFunc(report.Outdated, func(a, b outdatedLabelEntry) int {
		return strings.Compare(a.BrandName, b.BrandName)
	})
	slices.SortFunc(report.NotFound, func(a, b notFoundLabelEntry) int {
		return strings.Compare(a.BrandName, b.BrandName)
	})

	report.HasIssues = len(report.Outdated) > 0 || len(report.NotFound) > 0
	return report
}

func (r labelReport) IssueMarkdown() string {
	var b strings.Builder

	fmt.Fprintf(&b, "Automated daily FDA label check on **%s** detected medications that need attention.\n\n", r.CheckedAt)

	if len(r.Outdated) > 0 {
		fmt.Fprintf(&b, "### Outdated FDA Labels (%d)\n\n", len(r.Outdated))
		b.WriteString("| Medication | Catalog File | Recorded Date | New FDA Posted Date | New FDA Label PDF |\n")
		b.WriteString("| --- | --- | --- | --- | --- |\n")
		for _, item := range r.Outdated {
			catalogFile := item.CatalogFile
			if catalogFile == "" {
				catalogFile = "-"
			} else {
				catalogFile = "`" + catalogFile + "`"
			}
			newLink := "-"
			if item.LatestLabelURL != "" {
				newLink = fmt.Sprintf("[View PDF](%s)", item.LatestLabelURL)
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n",
				item.BrandName,
				catalogFile,
				item.CurrentLabelUpdated,
				item.LatestLabelDate,
				newLink,
			)
		}
		b.WriteString("\n")
	}

	if len(r.NotFound) > 0 {
		fmt.Fprintf(&b, "### Unable to Check via Drugs@FDA (%d)\n\n", len(r.NotFound))
		b.WriteString("| Medication | Catalog File | Application # | Current Label |\n")
		b.WriteString("| --- | --- | --- | --- |\n")
		for _, item := range r.NotFound {
			catalogFile := item.CatalogFile
			if catalogFile == "" {
				catalogFile = "-"
			} else {
				catalogFile = "`" + catalogFile + "`"
			}
			appNum := item.ApplicationNumber
			if appNum == "" {
				appNum = "-"
			}
			currentLink := "-"
			if item.CurrentLabelURL != "" {
				currentLink = fmt.Sprintf("[Current PDF](%s)", item.CurrentLabelURL)
			}
			fmt.Fprintf(&b, "| %s | %s | `%s` | %s |\n",
				item.BrandName,
				catalogFile,
				appNum,
				currentLink,
			)
		}
		b.WriteString("\n")
	}

	b.WriteString("### How to update\n\n")
	b.WriteString("1. Open each new FDA label PDF link above and verify it applies to the medication.\n")
	b.WriteString("2. Update `fda_label_file` and `fda_label_file_updated` in the corresponding `catalog/*.json` file.\n")
	b.WriteString("3. Merge the update to `main` — the next deployment will automatically close this issue once all labels are up to date.\n")

	return b.String()
}

func writeLabelReportJSON(path string, report labelReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("failed marshaling label report JSON: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0644); err != nil {
		return fmt.Errorf("failed writing label report JSON to %s: %w", path, err)
	}
	return nil
}

func writeLabelReportMarkdown(path string, report labelReport) error {
	if err := os.WriteFile(path, []byte(report.IssueMarkdown()), 0644); err != nil {
		return fmt.Errorf("failed writing label report markdown to %s: %w", path, err)
	}
	return nil
}

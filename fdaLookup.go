package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

// The label check uses openFDA's Drugs@FDA dataset (https://open.fda.gov/apis/drug/drugsfda/),
// the JSON API behind https://www.accessdata.fda.gov/scripts/cder/daf/. For each
// application it lists the approved label PDFs (the same accessdata.fda.gov links the
// catalog uses) with the date each was posted. A product is outdated when FDA has
// posted a label after the one the catalog links to.
const drugsAtFDAAPI = "https://api.fda.gov/drug/drugsfda.json"
const rateLimitSeconds = 1

// labelAppNumberRe pulls the 6-digit NDA/BLA application number out of an FDA label URL,
// e.g. .../label/2026/213051s032s035lbl.pdf -> 213051
var labelAppNumberRe = regexp.MustCompile(`/drugsatfda_docs/label/\d{4}/(\d{6})`)

type drugsAtFDAResponse struct {
	Results []struct {
		ApplicationNumber string `json:"application_number"`
		Submissions       []struct {
			SubmissionType       string `json:"submission_type"`
			SubmissionNumber     string `json:"submission_number"`
			SubmissionStatusDate string `json:"submission_status_date"`
			ApplicationDocs      []struct {
				Type string `json:"type"`
				URL  string `json:"url"`
				Date string `json:"date"` // YYYYMMDD the document was posted
			} `json:"application_docs"`
		} `json:"submissions"`
	} `json:"results"`
}

type labelDoc struct {
	URL    string
	Posted time.Time
}

// normalizeLabelURL makes FDA's inconsistently written links comparable
// (http vs https, stray spaces, letter case).
func normalizeLabelURL(u string) string {
	u = strings.ToLower(strings.TrimSpace(u))
	u = strings.Replace(u, "http://", "https://", 1)
	return strings.ReplaceAll(u, " ", "")
}

func labelAppNumber(labelURL string) (string, error) {
	m := labelAppNumberRe.FindStringSubmatch(labelURL)
	if m == nil {
		return "", fmt.Errorf("no application number found in FDA label URL %q", labelURL)
	}
	return m[1], nil
}

// fetchLabelDocs returns every label document Drugs@FDA lists for an application number.
// An empty slice with a nil error means Drugs@FDA has nothing for it.
func fetchLabelDocs(c *http.Client, appNumber string) ([]labelDoc, error) {
	u, _ := url.Parse(drugsAtFDAAPI)
	q := u.Query()
	q.Set("search", fmt.Sprintf(`application_number:"NDA%s" OR application_number:"BLA%s"`, appNumber, appNumber))
	q.Set("limit", "5")
	u.RawQuery = q.Encode()

	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("error building Drugs@FDA request: %w", err)
	}
	req.Header.Set("User-Agent", "pugnarehealth.org/1.0")

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("error making Drugs@FDA request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound { // openFDA's "No matches found!"
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Drugs@FDA returned non-200 status (%d) url: %s", resp.StatusCode, u.String())
	}

	var data drugsAtFDAResponse
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("failed to decode Drugs@FDA json response: %w", err)
	}

	docs := []labelDoc{}
	for _, r := range data.Results {
		for _, s := range r.Submissions {
			for _, d := range s.ApplicationDocs {
				if d.Type != "Label" || d.URL == "" {
					continue
				}
				date := d.Date
				if date == "" {
					date = s.SubmissionStatusDate
				}
				posted, err := time.Parse("20060102", date)
				if err != nil {
					return nil, fmt.Errorf("error parsing Drugs@FDA date %q for %s: %w", date, d.URL, err)
				}
				docs = append(docs, labelDoc{URL: strings.TrimSpace(d.URL), Posted: posted})
			}
		}
	}
	return docs, nil
}

type productList []product

func (list productList) checkForLabelUpdates() error {
	checkCount := 0
	for _, p := range list {
		if !p.SkipFDALabel {
			checkCount++
		}
	}
	fmt.Println("starting Drugs@FDA label check for", checkCount, "products")
	fmt.Printf("network will take ~%d sec for rate limiting.\n", rateLimitSeconds*checkCount)

	l := rate.NewLimiter(rate.Every(rateLimitSeconds*time.Second), 1)
	c := &http.Client{Timeout: 30 * time.Second}
	cache := map[string][]labelDoc{} // several products can share one application

	for i, p := range list {
		if p.SkipFDALabel {
			continue
		}
		appNumber, err := labelAppNumber(p.FDALabelFile)
		if err != nil {
			return fmt.Errorf("%s: %w", p.BrandName, err)
		}
		list[i].FDAApplicationNum = appNumber
		docs, ok := cache[appNumber]
		if !ok {
			if err := l.Wait(context.Background()); err != nil {
				return fmt.Errorf("error waiting for rate limiter: %w", err)
			}
			if docs, err = fetchLabelDocs(c, appNumber); err != nil {
				return fmt.Errorf("%s: %w", p.BrandName, err)
			}
			cache[appNumber] = docs
		}

		if len(docs) == 0 {
			fmt.Printf("%s: Drugs@FDA lists no labels for application %s. Marking as not found.\n", p.BrandName, appNumber)
			list[i].FDALabelRecencyNotFound = true
			continue
		}

		newest := docs[0]
		var linked *labelDoc
		for j, d := range docs {
			if d.Posted.After(newest.Posted) {
				newest = d
			}
			if normalizeLabelURL(d.URL) == normalizeLabelURL(p.FDALabelFile) {
				linked = &docs[j]
			}
		}

		// Normally the catalog's PDF is in FDA's list, and anything posted after it is newer.
		// openFDA can lag accessdata.fda.gov by a few days, so a link it hasn't indexed yet
		// is compared by the catalog's recorded update date instead.
		since := time.Time{}
		if linked != nil {
			since = linked.Posted
		} else {
			if since, err = time.Parse("2006-01-02", p.FDALabelUpdated); err != nil {
				return fmt.Errorf("error parsing FDA label updated date for %s: %w", p.BrandName, err)
			}
			fmt.Printf("%s: linked label isn't indexed by Drugs@FDA yet; comparing against recorded date %s.\n",
				p.BrandName, p.FDALabelUpdated)
		}

		if newest.Posted.After(since) {
			newestURL := strings.Replace(newest.URL, "http://", "https://", 1)
			newestDate := newest.Posted.Format("2006-01-02")
			fmt.Printf("%s: OUTDATED. FDA posted a newer label on %s:\n    %s\n",
				p.BrandName, newestDate, newestURL)
			list[i].FDALabelNeedsUpdate = true
			list[i].LatestFDALabelDate = newestDate
			list[i].LatestFDALabelFile = newestURL
			continue
		}
		fmt.Printf("%s: up to date.\n", p.BrandName)
	}
	return nil
}

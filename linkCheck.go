package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	linkCheckTimeout      = 20 * time.Second
	linkCheckPerHostDelay = 250 * time.Millisecond
	linkCheckConcurrency  = 6
	linkCheckUserAgent    = "Mozilla/5.0 (compatible; pugnarehealth.org/1.0; +https://pugnarehealth.org)"
)

type linkCheckTarget struct {
	URL      string
	Kind     string // "fda_label" or "savings"
	Products []string
}

type linkCheckResult struct {
	Target     linkCheckTarget
	StatusCode int
	Warning    string
	Err        error
}

// collectLinkTargets gathers and deduplicates all FDA label and savings URLs
// across the catalog, sorted deterministically by URL.
func collectLinkTargets(products []product) []linkCheckTarget {
	byURL := make(map[string]*linkCheckTarget)

	add := func(rawURL, kind, brand string) {
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" {
			return
		}
		target, exists := byURL[rawURL]
		if !exists {
			target = &linkCheckTarget{
				URL:  rawURL,
				Kind: kind,
			}
			byURL[rawURL] = target
		} else if kind == "fda_label" {
			target.Kind = kind
		}
		if !slices.Contains(target.Products, brand) {
			target.Products = append(target.Products, brand)
		}
	}

	for _, p := range products {
		if strings.TrimSpace(p.FDALabelFile) != "" {
			add(p.FDALabelFile, "fda_label", p.BrandName)
		}
		for _, s := range p.Savings {
			if strings.TrimSpace(s.Link) != "" {
				add(s.Link, "savings", p.BrandName)
			}
		}
	}

	targets := make([]linkCheckTarget, 0, len(byURL))
	for _, t := range byURL {
		slices.Sort(t.Products)
		targets = append(targets, *t)
	}
	slices.SortFunc(targets, func(a, b linkCheckTarget) int {
		return strings.Compare(a.URL, b.URL)
	})
	return targets
}

func doLinkRequest(ctx context.Context, client *http.Client, method, rawURL string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", linkCheckUserAgent)
	req.Header.Set("Accept", "text/html,application/pdf,application/xhtml+xml,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	// Drain a tiny prefix on small responses or just close without reading large PDFs.
	_, _ = io.CopyN(io.Discard, resp.Body, 512)
	resp.Body.Close()
	return resp.StatusCode, nil
}

func shouldFallbackToGET(status int) bool {
	switch status {
	case http.StatusBadRequest,
		http.StatusForbidden,
		http.StatusMethodNotAllowed,
		http.StatusNotAcceptable,
		http.StatusTooManyRequests,
		http.StatusNotImplemented:
		return true
	default:
		return status >= 500
	}
}

func checkSingleLink(ctx context.Context, client *http.Client, target linkCheckTarget) linkCheckResult {
	status, err := doLinkRequest(ctx, client, http.MethodHead, target.URL)
	if err != nil || shouldFallbackToGET(status) {
		getStatus, getErr := doLinkRequest(ctx, client, http.MethodGet, target.URL)
		if getErr == nil {
			status, err = getStatus, nil
		} else if err == nil {
			// Keep the HEAD status if GET failed due to a transient error.
		} else {
			err = getErr
		}
	}

	res := linkCheckResult{
		Target:     target,
		StatusCode: status,
	}
	if err != nil {
		res.Err = err
		return res
	}
	if status >= 200 && status < 400 {
		return res
	}
	// Many pharma websites put Akamai/Cloudflare WAFs in front of savings pages
	// that return 403 or 429 to automated CI runners even when the page is live.
	// Warn on 403/429 for third-party savings URLs, but fail hard on 404/410/5xx
	// and on any non-2xx/3xx status for FDA label PDFs.
	if target.Kind == "savings" && (status == http.StatusForbidden || status == http.StatusTooManyRequests) {
		res.Warning = fmt.Sprintf("HTTP %d (likely automated-request bot protection)", status)
		return res
	}
	res.Err = fmt.Errorf("HTTP %d", status)
	return res
}

type hostPacer struct {
	mu    sync.Mutex
	delay time.Duration
	last  map[string]time.Time
}

func newHostPacer(delay time.Duration) *hostPacer {
	return &hostPacer{
		delay: delay,
		last:  make(map[string]time.Time),
	}
}

func (p *hostPacer) wait(ctx context.Context, rawURL string) error {
	if p.delay <= 0 {
		return nil
	}
	host := rawURL
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		host = strings.ToLower(u.Host)
	}

	p.mu.Lock()
	next := p.last[host].Add(p.delay)
	now := time.Now()
	var waitDur time.Duration
	if next.After(now) {
		waitDur = next.Sub(now)
		p.last[host] = next
	} else {
		p.last[host] = now
	}
	p.mu.Unlock()

	if waitDur <= 0 {
		return nil
	}
	timer := time.NewTimer(waitDur)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func checkCatalogLinksWithClient(ctx context.Context, products []product, client *http.Client, perHostDelay time.Duration) ([]linkCheckResult, error) {
	targets := collectLinkTargets(products)
	results := make([]linkCheckResult, len(targets))
	if len(targets) == 0 {
		return results, nil
	}

	pacer := newHostPacer(perHostDelay)
	sem := make(chan struct{}, linkCheckConcurrency)
	var wg sync.WaitGroup

	for i, target := range targets {
		wg.Add(1)
		go func(idx int, t linkCheckTarget) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			if err := pacer.wait(ctx, t.URL); err != nil {
				results[idx] = linkCheckResult{Target: t, Err: err}
				return
			}
			results[idx] = checkSingleLink(ctx, client, t)
		}(i, target)
	}
	wg.Wait()

	var failed int
	for _, r := range results {
		if r.Err != nil {
			failed++
		}
	}
	if failed > 0 {
		return results, fmt.Errorf("%d of %d catalog link(s) failed reachability checks", failed, len(results))
	}
	return results, nil
}

func checkCatalogLinks(products []product) error {
	targets := collectLinkTargets(products)
	fmt.Printf("Checking %d unique catalog URLs...\n", len(targets))

	client := &http.Client{Timeout: linkCheckTimeout}
	results, err := checkCatalogLinksWithClient(context.Background(), products, client, linkCheckPerHostDelay)

	var warnings, failures int
	for _, r := range results {
		productsLabel := strings.Join(r.Target.Products, ", ")
		switch {
		case r.Err != nil:
			failures++
			fmt.Printf("  FAIL [%s] (%s): %s -> %v\n", r.Target.Kind, productsLabel, r.Target.URL, r.Err)
		case r.Warning != "":
			warnings++
			fmt.Printf("  WARN [%s] (%s): %s -> %s\n", r.Target.Kind, productsLabel, r.Target.URL, r.Warning)
		default:
			fmt.Printf("  OK   [%s] (%s): %s (HTTP %d)\n", r.Target.Kind, productsLabel, r.Target.URL, r.StatusCode)
		}
	}
	fmt.Printf("Link check summary: %d checked, %d warning(s), %d failure(s)\n", len(results), warnings, failures)
	return err
}

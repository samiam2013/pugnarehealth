package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

const repoPath = "./"

// relative to the root of the repo, not the current working directory
const medCatalogPath = "catalog/"

var medTypeEnum = NewEnum([]string{
	"CGM",
	"SGLT-2",
	"GLP-1",
	"DPP-4",
	"Insulin Delivery System",
	"Insulin",
})

var adminRouteEnum = NewEnum([]string{
	"Oral Tablet",
	"Subcutaneous Injection",
	"Automatic Applicator",
	"Tubeless Insulin Pump",
})

var savingsTypeEnum = NewEnum([]string{
	"Copay Discount Card",
	"Patient Assistance Program",
	"Medicare Prescription Payment Plan",
	"Free Trial Offer",
})

// colorClassEnum must stay in sync with the .gradient-* utility classes in public/styles.css
// (verified by TestColorClassEnumMatchesCSS).
var colorClassEnum = NewEnum([]string{
	"gradient-blue",
	"gradient-indigo",
	"gradient-purple",
	"gradient-pink",
	"gradient-teal",
	"gradient-emerald",
	"gradient-orange",
	"gradient-amber",
	"gradient-cyan",
	"gradient-sky",
	"gradient-red",
	"gradient-yellow",
	"gradient-lime",
	"gradient-fuchsia",
	"gradient-gray",
	"gradient-stone",
	"gradient-violet",
	"gradient-green",
	"gradient-rose",
})

func main() {
	var skipUpdateCheck bool
	var checkLinks bool
	var labelReportPath string
	var labelReportMDPath string
	flag.BoolVar(&skipUpdateCheck, "skip-update-check", false, "Render normally but don't check FDA api for label updates")
	flag.BoolVar(&checkLinks, "check-links", false, "Verify savings URLs and FDA label PDF URLs are reachable via HTTP HEAD/GET")
	flag.StringVar(&labelReportPath, "label-report", "", "Write FDA label check report JSON to this path")
	flag.StringVar(&labelReportMDPath, "label-report-md", "", "Write FDA label check issue body Markdown to this path")
	flag.Parse()

	fmt.Println("starting render...")
	products, err := getCatalog()
	if err != nil {
		fmt.Println("Error getting catalog:", err)
		os.Exit(1)
	}

	// validate the products
	for _, p := range products {
		if err = p.Validate(); err != nil {
			fmt.Printf("Validation error for product %s: %v\n", p.BrandName, err)
			os.Exit(1)
		}
	}

	if checkLinks {
		if err := checkCatalogLinks(products); err != nil {
			fmt.Println("Error checking catalog links:", err)
			os.Exit(1)
		}
	}

	now := time.Now().UTC()

	if !skipUpdateCheck {
		if err := products.checkForLabelUpdates(); err != nil {
			fmt.Println("Error checking for FDA label updates:", err)
			os.Exit(1)
		}
		if labelReportPath != "" || labelReportMDPath != "" {
			report := buildLabelReport(products, now)
			if labelReportPath != "" {
				if err := writeLabelReportJSON(labelReportPath, report); err != nil {
					fmt.Println("Error writing label report JSON:", err)
					os.Exit(1)
				}
			}
			if labelReportMDPath != "" {
				if err := writeLabelReportMarkdown(labelReportMDPath, report); err != nil {
					fmt.Println("Error writing label report markdown:", err)
					os.Exit(1)
				}
			}
		}
	}

	// sort the products by ListPosition
	// products with ListPosition 0 (not set) go to the end
	sortedProducts := []product{}
	unsortedProducts := []product{}
	for _, p := range products {
		if p.ListPosition > 0 {
			sortedProducts = append(sortedProducts, p)
		} else {
			unsortedProducts = append(unsortedProducts, p)
		}
	}
	// sort the sortedProducts slice
	slices.SortFunc(sortedProducts, func(a, b product) int {
		return a.ListPosition - b.ListPosition
	})
	// append the unsorted products to the end
	sortedProducts = append(sortedProducts, unsortedProducts...)
	products = sortedProducts

	opts := renderOptions{
		CheckedAt:  now,
		FDAChecked: !skipUpdateCheck,
	}
	if err = renderIndex(products, opts); err != nil {
		fmt.Println("Error rendering index:", err)
		os.Exit(1)
	}
}

func validateFDALabelLink(p product) error {
	// make sure the updated date is in YYYY-MM-DD format
	updateTime, err := time.Parse("2006-01-02", p.FDALabelUpdated)
	if err != nil {
		return fmt.Errorf("Failed: FDA label updated date '%s' for product '%s' is not in YYYY-MM-DD format: %w", p.FDALabelUpdated, p.BrandName, err)
	}
	// it's impossible to have updated the label in the future
	if updateTime.After(time.Now()) {
		return fmt.Errorf("Failed: FDA label updated date '%s' for product '%s' is in the future", p.FDALabelUpdated, p.BrandName)
	}
	// make sure the link is to FDA's label repository
	if !strings.HasPrefix(p.FDALabelFile, "https://www.accessdata.fda.gov/drugsatfda_docs/label/") {
		return fmt.Errorf("Failed: FDA label file link '%s' for product '%s' is not a valid FDA label repository URL", p.FDALabelFile, p.BrandName)
	}
	// make sure the link is valid (parses as a URL)
	u, err := url.ParseRequestURI(p.FDALabelFile)
	if err != nil {
		return fmt.Errorf("Failed: FDA label file link '%s' for product '%s' is not a valid URL", p.FDALabelFile, p.BrandName)
	}
	// it has to be a link to a PDF
	if !strings.HasSuffix(strings.ToLower(u.Path), ".pdf") {
		return fmt.Errorf("Failed: FDA label file link '%s' for product '%s' is not a link to a PDF file", p.FDALabelFile, p.BrandName)
	}
	// the label check finds the application's other labels by this number
	if _, err := labelAppNumber(p.FDALabelFile); err != nil {
		return fmt.Errorf("Failed: FDA label file link '%s' for product '%s': %w", p.FDALabelFile, p.BrandName, err)
	}
	return nil
}

type product struct {
	IngredientName          string        `json:"ingredient_name"`
	BrandName               string        `json:"brand_name"`
	MedicineType            string        `json:"medicine_type"`
	AdminRoute              string        `json:"administration_route"`
	DoseFrequency           string        `json:"dose_frequency,omitempty"`
	Savings                 []savingsInfo `json:"savings"`
	SkipFDALabel            bool          `json:"skip_fda_label,omitempty"`
	FDALabelFile            string        `json:"fda_label_file,omitempty"`
	FDALabelUpdated         string        `json:"fda_label_file_updated,omitempty"` // YYYY-MM-DD
	FDALabelNeedsUpdate     bool          `json:"fda_label_needs_update,omitempty"`
	FDALabelRecencyNotFound bool          `json:"fda_label_not_found,omitempty"` // if we couldn't find a matching label in the FDA lookup
	ColorClass              string        `json:"color_class,omitempty"`
	ListPosition            int           `json:"list_position,omitempty"`

	// Runtime metadata populated during catalog load and FDA checks.
	SourceFile         string `json:"-"`
	LatestFDALabelFile string `json:"-"`
	LatestFDALabelDate string `json:"-"`
	FDAApplicationNum  string `json:"-"`
}

func (p product) Validate() error {
	// Check that the unconstrained fields are not empty
	if slices.Contains([]string{p.BrandName, p.IngredientName, p.DoseFrequency}, "") {
		return fmt.Errorf("Failed: Brand name '%s', ingredient name '%s', "+
			"and dose frequency '%s' cannot be empty for product '%s'",
			p.BrandName, p.IngredientName, p.DoseFrequency, p.BrandName)
	}
	if len(p.Savings) == 0 {
		return fmt.Errorf("Failed: Savings information is empty for product '%s'", p.BrandName)
	}

	// check the medicine type is one in the list
	if err := medTypeEnum.CheckError(p.MedicineType); err != nil {
		return errors.Join(fmt.Errorf("Failed: Medicine type '%s' for product '%s' is invalid. ", p.MedicineType, p.BrandName), err)
	}

	// check the administration route is one in the list
	if err := adminRouteEnum.CheckError(p.AdminRoute); err != nil {
		return errors.Join(fmt.Errorf("Failed: Administration route '%s' for product '%s' is invalid. ", p.AdminRoute, p.BrandName), err)
	}

	// check the color class is one in the supported CSS palette
	if err := colorClassEnum.CheckError(p.ColorClass); err != nil {
		return errors.Join(fmt.Errorf("Failed: Color class '%s' for product '%s' is invalid. ", p.ColorClass, p.BrandName), err)
	}

	// validate each savings program's phone and link
	for _, s := range p.Savings {
		if err := s.Validate(); err != nil {
			return fmt.Errorf("Failed: Savings program '%s' for product '%s' is invalid: %v", s.Description, p.BrandName, err)
		}
	}

	// products checked for label updates need an FDA label link to check against
	if !p.SkipFDALabel && strings.TrimSpace(p.FDALabelFile) == "" {
		return fmt.Errorf("Failed: product '%s' needs an fda_label_file, or set skip_fda_label", p.BrandName)
	}

	// if there is an fda label link, validate it
	if strings.TrimSpace(p.FDALabelFile) != "" {
		if err := validateFDALabelLink(p); err != nil {
			return fmt.Errorf("Failed: FDA label validation for product '%s': %v", p.BrandName, err)
		}
	}

	return nil
}

type savingsInfo struct {
	Type        string `json:"type"`
	Description string `json:"description"`
	Phone       string `json:"phone,omitempty"`
	Link        string `json:"link,omitempty"`
	Eligibility struct {
		PrivateInsurance    bool     `json:"private_insurance,omitempty"`
		GovernmentInsurance bool     `json:"government_insurance,omitempty"`
		CashPay             bool     `json:"cash_pay,omitempty"`
		OtherCriteria       []string `json:"other_criteria,omitempty"`
	} `json:"eligibility,omitempty"`
}

func (s savingsInfo) Validate() error {
	phoneRe := regexp.MustCompile(`^1-\d{3}-\d{3}-\d{4}$`)
	if strings.TrimSpace(s.Description) == "" {
		return errors.New("Savings description cannot be empty for product")
	}
	if strings.TrimSpace(s.Phone) != "" {
		if !phoneRe.MatchString(s.Phone) {
			return fmt.Errorf("Phone number '%s' is not in the format 1-800-555-5555", s.Phone)
		}
	}
	if strings.TrimSpace(s.Link) != "" {
		if !strings.HasPrefix(s.Link, "http://") && !strings.HasPrefix(s.Link, "https://") {
			return fmt.Errorf("Link '%s' for product '%s' is not a valid URL (must start with http:// or https://)", s.Link, s.Description)
		}
	}
	if err := savingsTypeEnum.CheckError(s.Type); err != nil {
		return fmt.Errorf("Invalid savings type '%s' for product '%s': %w", s.Type, s.Description, err)
	}

	return nil
}

func getCatalog() (productList, error) {
	// get the list of files in that folder, accumulate files that end in .json
	files := []string{}
	entries, err := os.ReadDir(repoPath + medCatalogPath)
	if err != nil {
		return []product{}, errors.Join(errors.New("failed reading catalog directory"), err)
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			files = append(files, entry.Name())
		}
	}
	fmt.Printf("Found %d JSON files in %s\n", len(files), medCatalogPath)
	// for each file, read and parse the JSON into a product struct, accumulate into a slice
	products := []product{}
	for _, file := range files {
		// fmt.Printf("Processing file: %s\n", file)
		content, err := os.ReadFile(repoPath + medCatalogPath + file)
		if err != nil {
			return []product{}, errors.Join(errors.New("failed reading file "+file), err)
		}

		var p product
		if err = json.Unmarshal(content, &p); err != nil {
			return []product{}, errors.Join(errors.New("failed parsing JSON in file "+file), err)
		}
		p.SourceFile = medCatalogPath + file
		products = append(products, p)
	}

	return products, nil
}

var slugifyRe = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(s string) string {
	slug := slugifyRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-")
	return strings.Trim(slug, "-")
}

type renderOptions struct {
	CheckedAt  time.Time
	FDAChecked bool
}

func renderIndex(products []product, opts renderOptions) error {
	outputFile, err := os.Create(repoPath + "public/index.html")
	if err != nil {
		return errors.Join(errors.New("failed creating index.html"), err)
	}
	defer outputFile.Close()

	if err = renderIndexWithOptions(products, opts, outputFile); err != nil {
		return err
	}

	fmt.Println(outputFile.Name() + " rendered successfully.")

	return nil
}

func renderIndexToWriter(products []product, w io.Writer) error {
	return renderIndexWithOptions(products, renderOptions{
		CheckedAt:  time.Now().UTC(),
		FDAChecked: false,
	}, w)
}

func renderIndexWithOptions(products []product, opts renderOptions, w io.Writer) error {
	// open the index.gohtml file, read its content
	content, err := os.ReadFile(repoPath + "index.gohtml")
	if err != nil {
		return errors.Join(errors.New("failed reading index.gohtml"), err)
	}
	indexTemplate := string(content)

	funcMap := template.FuncMap{
		"hasPrefix": strings.HasPrefix,
		"slugify":   slugify,
		"subtract": func(a, b int) int {
			return a - b
		},
	}

	t, err := template.New("index").Funcs(funcMap).Parse(indexTemplate)
	if err != nil {
		return errors.Join(errors.New("failed parsing index.gohtml template"), err)
	}

	checkedAt := opts.CheckedAt
	if checkedAt.IsZero() {
		checkedAt = time.Now().UTC()
	}
	checkedAt = checkedAt.UTC()

	data := struct {
		Products           []product
		FDAChecked         bool
		CheckedDateISO     string
		CheckedDateDisplay string
	}{
		Products:           products,
		FDAChecked:         opts.FDAChecked,
		CheckedDateISO:     checkedAt.Format("2006-01-02"),
		CheckedDateDisplay: checkedAt.Format("Jan 2, 2006"),
	}

	if err = t.Execute(w, data); err != nil {
		return errors.Join(errors.New("failed executing template for index.html"), err)
	}

	return nil
}

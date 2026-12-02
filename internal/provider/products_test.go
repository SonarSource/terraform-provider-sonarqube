package provider

import (
	"bufio"
	"os"
	"regexp"
	"strings"
	"testing"
)

// productsOfPackage gives the Products value of PRODUCTS.md that each package
// requires.
var productsOfPackage = map[string]string{
	"shared": "Shared",
	"cloud":  "SonarQube Cloud",
	"server": "SonarQube Server",
}

// productsRow is a row of a table in PRODUCTS.md.
type productsRow struct {
	line             int
	products, reason string
}

var productsRowPattern = regexp.MustCompile("^\\| `(sonarqube_[a-z0-9_]+)` \\| ([^|]*) \\| ([^|]*) \\|$")

// readProducts gives the rows of the "Resources" and "Data sources" tables of
// PRODUCTS.md by type.
func readProducts(t *testing.T) map[typeKey]productsRow {
	t.Helper()

	f, err := os.Open("PRODUCTS.md")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	rows := map[typeKey]productsRow{}
	section := ""
	scanner := bufio.NewScanner(f)
	for line := 1; scanner.Scan(); line++ {
		text := scanner.Text()
		if heading, ok := strings.CutPrefix(text, "## "); ok {
			section = heading
			continue
		}
		if !strings.HasPrefix(text, "| `") {
			continue
		}
		m := productsRowPattern.FindStringSubmatch(text)
		if m == nil || (section != "Resources" && section != "Data sources") {
			t.Errorf("PRODUCTS.md:%d is not a row of the Resources or Data sources table: | `type name` | Products | Reason |.", line)
			continue
		}
		key := typeKey{m[1], section == "Data sources"}
		if previous, ok := rows[key]; ok {
			t.Errorf("PRODUCTS.md:%d repeats the row of %v from line %d.", line, key, previous.line)
		}
		rows[key] = productsRow{line: line, products: strings.TrimSpace(m[2]), reason: strings.TrimSpace(m[3])}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return rows
}

// Each type has a row in PRODUCTS.md, with the products that its name gives
// and a reason. See "Before you add a resource or data source" in AGENTS.md.
func TestProductsInventory(t *testing.T) {
	t.Parallel()

	rows := readProducts(t)
	registered := map[typeKey]bool{}
	for _, r := range registeredTypes(t) {
		registered[r.typeKey] = true
		row, ok := rows[r.typeKey]
		if !ok {
			t.Errorf("%v has no row in internal/provider/PRODUCTS.md. Add the decision and its reason. See \"Before you add a resource or data source\" in AGENTS.md.", r.typeKey)
			continue
		}
		pkg, _ := expectedNames(r.name)
		if want := productsOfPackage[pkg]; row.products != want {
			t.Errorf("PRODUCTS.md:%d gives %q for %v. Its name requires %q.", row.line, row.products, r.typeKey, want)
		}
		if row.reason == "" {
			t.Errorf("PRODUCTS.md:%d gives no reason for %v.", row.line, r.typeKey)
		}
	}
	for key, row := range rows {
		if !registered[key] {
			t.Errorf("PRODUCTS.md:%d has a row for %v, but the provider does not register it. Remove the row, or register the type.", row.line, key)
		}
	}
}

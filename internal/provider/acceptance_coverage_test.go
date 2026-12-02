package provider

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// configBlock matches a block of a Terraform configuration, such as
// `resource "sonarqube_group" "test"`.
var configBlock = regexp.MustCompile(`\b(resource|data)\s+"(sonarqube_[a-z0-9_]+)"`)

// sharedAcceptanceTests gives the file of the acceptance test of a resource
// whose test is not in the file of its own name.
var sharedAcceptanceTests = map[string]string{
	// One test covers both resources, so that one enterprise license is enough.
	"sonarqube_cloud_enterprise_organization": "enterprise_resource_acc_test.go",
}

// acceptanceFile is a parsed *_acc_test.go file.
type acceptanceFile struct {
	path string
	fset *token.FileSet
	*ast.File
}

// parseAcceptanceFiles parses the *_acc_test.go files of the package in dir,
// by base name. It reports a file that is not in the external test package:
// the acceptance tests start the provider, which imports the product packages.
func parseAcceptanceFiles(t *testing.T, dir string) map[string]acceptanceFile {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join(dir, "*_acc_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]acceptanceFile{}
	fset := token.NewFileSet()
	for _, path := range paths {
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Base(dir) + "_test"; file.Name.Name != want {
			t.Errorf("%s is in package %s. Put it in package %s. See \"Adding or changing a resource or data source\" in AGENTS.md.", path, file.Name.Name, want)
		}
		files[filepath.Base(path)] = acceptanceFile{path, fset, file}
	}
	return files
}

// configures tells if a string literal of f declares the type in a Terraform
// configuration.
func (f acceptanceFile) configures(key typeKey) bool {
	found := false
	ast.Inspect(f.File, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if found || !ok || lit.Kind != token.STRING {
			return !found
		}
		value, err := strconv.Unquote(lit.Value)
		if err != nil {
			return true
		}
		for _, m := range configBlock.FindAllStringSubmatch(value, -1) {
			found = found || typeKey{m[2], m[1] == "data"} == key
		}
		return !found
	})
	return found
}

// importsAndChecksDestroy tells if f has a test step with ImportState: true.
// It also gives the line of each resource.TestCase that does not set
// CheckDestroy to a function.
func (f acceptanceFile) importsAndChecksDestroy() (imports bool, noCheckDestroy []int) {
	ast.Inspect(f.File, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		if isIdent(field(lit, "ImportState"), "true") {
			imports = true
		}
		if value := field(lit, "CheckDestroy"); isTestCase(lit.Type) && (value == nil || isIdent(value, "nil")) {
			noCheckDestroy = append(noCheckDestroy, f.fset.Position(lit.Pos()).Line)
		}
		return true
	})
	return imports, noCheckDestroy
}

func isIdent(expr ast.Expr, name string) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == name
}

func isTestCase(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "TestCase" {
		return false
	}
	return isIdent(sel.X, "resource")
}

func field(lit *ast.CompositeLit, name string) ast.Expr {
	for _, elt := range lit.Elts {
		if kv, ok := elt.(*ast.KeyValueExpr); ok {
			if key, ok := kv.Key.(*ast.Ident); ok && key.Name == name {
				return kv.Value
			}
		}
	}
	return nil
}

// Each type has an acceptance test. For a resource, the test is in the file of
// its name, such as group_resource_acc_test.go, with an import step, and each
// TestCase of that file has a CheckDestroy. See "Adding or changing a resource or data source" in
// AGENTS.md.
func TestEachTypeHasAnAcceptanceTest(t *testing.T) {
	t.Parallel()

	byPackage := map[string]map[string]acceptanceFile{}
	for _, r := range registeredTypes(t) {
		files, ok := byPackage[r.pkg]
		if !ok {
			files = parseAcceptanceFiles(t, r.pkg)
			byPackage[r.pkg] = files
		}
		if r.dataSource {
			checkDataSourceTest(t, r, files)
		} else {
			checkResourceTest(t, r, files)
		}
	}
}

func checkDataSourceTest(t *testing.T, r registeredType, files map[string]acceptanceFile) {
	t.Helper()

	for _, f := range files {
		if f.configures(r.typeKey) {
			return
		}
	}
	t.Errorf("%v is in no configuration of the *_acc_test.go files in internal/provider/%s. Add an acceptance test.", r.typeKey, r.pkg)
}

func checkResourceTest(t *testing.T, r registeredType, files map[string]acceptanceFile) {
	t.Helper()

	name, ok := sharedAcceptanceTests[r.name]
	if !ok {
		name = strings.TrimSuffix(r.file, ".go") + "_acc_test.go"
	}
	f, ok := files[name]
	if !ok {
		t.Errorf("%v has no acceptance test. Add internal/provider/%s/%s.", r.typeKey, r.pkg, name)
		return
	}
	if !f.configures(r.typeKey) {
		t.Errorf("%v is in no configuration of %s.", r.typeKey, f.path)
	}
	imports, noCheckDestroy := f.importsAndChecksDestroy()
	if !imports {
		t.Errorf("%s has no ImportState step. Add an import step for %v.", f.path, r.typeKey)
	}
	for _, line := range noCheckDestroy {
		t.Errorf("%s:%d: the TestCase has no CheckDestroy. Add one that checks what the destroy of %v did on the server.", f.path, line, r.typeKey)
	}
}

func TestImportsAndChecksDestroy(t *testing.T) {
	t.Parallel()

	const src = `package cloud_test

func TestAccWithCheck(t *testing.T) {
	resource.Test(t, resource.TestCase{
		CheckDestroy: checkGone,
		Steps: []resource.TestStep{{Config: config}, {ResourceName: address, ImportState: true}},
	})
}

func TestAccWithout(t *testing.T) {
	resource.Test(t, resource.TestCase{
		Steps: []resource.TestStep{{Config: config}},
	})
}

func TestAccWithNil(t *testing.T) {
	resource.Test(t, resource.TestCase{CheckDestroy: nil})
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "x_resource_acc_test.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	imports, noCheckDestroy := acceptanceFile{"x_resource_acc_test.go", fset, file}.importsAndChecksDestroy()
	if !imports {
		t.Error("the import step was not found")
	}
	if want := []int{11, 17}; !slices.Equal(noCheckDestroy, want) {
		t.Errorf("TestCases without a CheckDestroy at lines %v, want %v", noCheckDestroy, want)
	}
}

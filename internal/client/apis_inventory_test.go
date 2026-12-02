package client

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// These tests keep APIS.md current. See "Keep the API inventory current" in
// AGENTS.md. Each error tells what to change.

// inventoryRow is a row of a table in APIS.md.
type inventoryRow struct {
	line      int
	file      string
	functions []string
	endpoint  string
	// endpoints are the code spans of endpoint that start with an HTTP
	// method. A cell can name more than one, with words between them.
	endpoints []string
	surface   string
	access    string
	sot       string
}

var (
	sectionHeading = regexp.MustCompile("^## .+ \\(`([a-z_]+\\.go)`\\)$")
	functionName   = regexp.MustCompile("^`([A-Z][A-Za-z0-9]*)`$")
	codeSpan       = regexp.MustCompile("`[^`]*`")
	httpMethod     = regexp.MustCompile("^`(GET|POST|PUT|PATCH|DELETE) ")
	endpointSpan   = regexp.MustCompile("^`[A-Z]+ (\\{url\\}|\\{api_url\\})(/[^ `]*)`$")
	publicCell     = regexp.MustCompile(`^\[Public\]\(https://[^ )]+\)$`)
	sotCell        = regexp.MustCompile("^(Yes|Yes, `[a-z]+`|Yes, not `[a-z]+` only|No|No \\((\\d{3}( `[^`]+`)?|no user)\\)|Not checked|Public projects only|Own organization only)$")
)

// accessValues are the values of the "Public or internal" column that have no
// link. A public endpoint with a docs page links it.
var accessValues = map[string]bool{
	"Internal":             true,
	"Public, no docs page": true,
}

// hostOfSurface gives the host placeholder that each surface answers at.
var hostOfSurface = map[string]string{
	"Web API v1": "{url}",
	"Web API v2": "{api_url}",
}

func readInventory(t *testing.T) []inventoryRow {
	t.Helper()

	f, err := os.Open("APIS.md")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	var rows []inventoryRow
	file := ""
	scanner := bufio.NewScanner(f)
	for line := 1; scanner.Scan(); line++ {
		text := scanner.Text()
		if strings.HasPrefix(text, "## ") {
			file = ""
			if m := sectionHeading.FindStringSubmatch(text); m != nil {
				file = m[1]
			}
			continue
		}
		if !strings.HasPrefix(text, "| `") {
			continue
		}
		row, err := parseRow(text, file)
		if err != nil {
			t.Errorf("APIS.md:%d %v", line, err)
			continue
		}
		row.line = line
		rows = append(rows, row)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("APIS.md has no rows. Did its format change?")
	}
	return rows
}

func parseRow(text, file string) (inventoryRow, error) {
	cells := strings.Split(strings.Trim(text, "|"), "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	if len(cells) != 5 {
		return inventoryRow{}, fmt.Errorf("has %d columns. Use Function, Endpoint, Surface, Public or internal, and SOT", len(cells))
	}
	if file == "" {
		return inventoryRow{}, fmt.Errorf("is not in a section whose heading names its file, such as \"## Groups (`groups.go`)\"")
	}
	row := inventoryRow{file: file, endpoint: cells[1], surface: cells[2], access: cells[3], sot: cells[4]}
	for _, span := range codeSpan.FindAllString(row.endpoint, -1) {
		if httpMethod.MatchString(span) {
			row.endpoints = append(row.endpoints, span)
		}
	}
	for name := range strings.SplitSeq(cells[0], ",") {
		m := functionName.FindStringSubmatch(strings.TrimSpace(name))
		if m == nil {
			return inventoryRow{}, fmt.Errorf("has %q, which is not a function name in backticks", name)
		}
		row.functions = append(row.functions, m[1])
	}
	return row, nil
}

func TestAPIInventoryRowFormat(t *testing.T) {
	t.Parallel()

	for _, row := range readInventory(t) {
		for _, problem := range rowProblems(row) {
			t.Errorf("APIS.md:%d: %s", row.line, problem)
		}
	}
}

func rowProblems(row inventoryRow) []string {
	var problems []string
	host, knownSurface := hostOfSurface[row.surface]
	if !knownSurface {
		problems = append(problems, fmt.Sprintf("the surface is %q. Use Web API v1 or Web API v2.", row.surface))
	}

	for _, span := range row.endpoints {
		problems = append(problems, endpointProblems(span, host)...)
	}
	if len(row.endpoints) == 0 {
		problems = append(problems, fmt.Sprintf("write the endpoint as `METHOD {url}/path` or `METHOD {api_url}/path`, not %s.", row.endpoint))
	}

	if !accessValues[row.access] && !publicCell.MatchString(row.access) {
		problems = append(problems, fmt.Sprintf("write Internal, \"Public, no docs page\", or [Public](link) with the docs page that marks the endpoint as public, not %q.", row.access))
	}
	if !sotCell.MatchString(row.sot) {
		problems = append(problems, fmt.Sprintf("%q is not an SOT value that APIS.md explains.", row.sot))
	}
	return problems
}

// endpointProblems checks one endpoint, such as `GET {url}/api/users/current`.
// host is empty when the surface of the row is not known.
func endpointProblems(span, host string) []string {
	m := endpointSpan.FindStringSubmatch(span)
	if m == nil {
		return []string{fmt.Sprintf("write the endpoint as `METHOD {url}/path` or `METHOD {api_url}/path`, not %s.", span)}
	}
	var problems []string
	if host != "" && m[1] != host {
		problems = append(problems, fmt.Sprintf("the surface answers at %s, but %s starts with %s.", host, span, m[1]))
	}
	if strings.HasPrefix(m[2], "/api/navigation/") {
		problems = append(problems, "do not use /api/navigation/*. These endpoints serve the web interface. See \"Implementation rules\" in AGENTS.md.")
	}
	return problems
}

// packageFunction is a function of this package, or a method of *Client.
type packageFunction struct {
	file  string
	calls []string
}

// packageFunctions parses the non-test files of this package and gives each
// function by name, with "Client." before a method of *Client.
func packageFunctions(t *testing.T) map[string]packageFunction {
	t.Helper()

	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	functions := map[string]packageFunction{}
	fset := token.NewFileSet()
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
				addFunction(functions, path, fn)
			}
		}
	}
	return functions
}

func addFunction(functions map[string]packageFunction, path string, fn *ast.FuncDecl) {
	name := fn.Name.Name
	clients := clientNames(fn.Type.Params)
	if fn.Recv != nil {
		if !isClientPointer(fn.Recv.List[0].Type) {
			return
		}
		name = "Client." + name
		clients = append(clients, clientNames(fn.Recv)...)
	}
	functions[name] = packageFunction{file: path, calls: usedFunctions(fn.Body, clients)}
}

func isClientPointer(expr ast.Expr) bool {
	star, ok := expr.(*ast.StarExpr)
	if !ok {
		return false
	}
	ident, ok := star.X.(*ast.Ident)
	return ok && ident.Name == "Client"
}

func clientNames(fields *ast.FieldList) []string {
	var names []string
	for _, field := range fields.List {
		if isClientPointer(field.Type) {
			for _, name := range field.Names {
				names = append(names, name.Name)
			}
		}
	}
	return names
}

// usedFunctions gives each use of a *Client method through one of clients,
// and each identifier that can name a function of the package. A use counts
// also as a value and in a function literal.
func usedFunctions(body *ast.BlockStmt, clients []string) []string {
	var used []string
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if x, ok := n.X.(*ast.Ident); ok && slices.Contains(clients, x.Name) {
				used = append(used, "Client."+n.Sel.Name)
			}
		case *ast.Ident:
			used = append(used, n.Name)
		}
		return true
	})
	return used
}

// sendingMethods gives, by name, the file of each exported *Client method that
// reaches send or do. do sends the request, and send builds it for do.
func sendingMethods(functions map[string]packageFunction) map[string]string {
	// Only a true result is kept: in a cycle, a false result can be partial.
	sends := map[string]bool{"Client.send": true, "Client.do": true}
	var reaches func(name string, seen map[string]bool) bool
	reaches = func(name string, seen map[string]bool) bool {
		if sends[name] {
			return true
		}
		if seen[name] {
			return false
		}
		seen[name] = true
		if slices.ContainsFunc(functions[name].calls, func(call string) bool {
			_, ok := functions[call]
			return ok && reaches(call, seen)
		}) {
			sends[name] = true
		}
		return sends[name]
	}

	methods := map[string]string{}
	for name, fn := range functions {
		method, ok := strings.CutPrefix(name, "Client.")
		if ok && ast.IsExported(method) && reaches(name, map[string]bool{}) {
			methods[method] = fn.file
		}
	}
	return methods
}

func TestAPIInventoryListsEachSendingMethod(t *testing.T) {
	t.Parallel()

	functions := packageFunctions(t)
	sending := sendingMethods(functions)
	if len(sending) == 0 {
		t.Fatal("found no method that reaches send or do. Did they change their names?")
	}

	listed := map[string]bool{}
	for _, row := range readInventory(t) {
		if _, err := os.Stat(row.file); err != nil {
			t.Errorf("APIS.md:%d is in the section of %s, but the package has no such file.", row.line, row.file)
		}
		for _, name := range row.functions {
			listed[name] = true
			if problem := listedMethodProblem(functions, sending, row.file, name); problem != "" {
				t.Errorf("APIS.md:%d %s", row.line, problem)
			}
		}
	}
	for name, file := range sending {
		if !listed[name] {
			t.Errorf("Client.%s in %s sends a request, but APIS.md does not list it. Add it to a row of the section of %s.", name, file, file)
		}
	}
}

// A function can call more than one endpoint, so it can be in more than one
// row, but each endpoint of a function can be in one row only.
func TestAPIInventoryListsEachEndpointOnce(t *testing.T) {
	t.Parallel()

	firstRow := map[[2]string]int{}
	for _, row := range readInventory(t) {
		for _, name := range row.functions {
			for _, span := range row.endpoints {
				key := [2]string{name, span}
				if line, ok := firstRow[key]; ok {
					t.Errorf("APIS.md:%d repeats %s with %s from line %d. Remove one of them.", row.line, name, span, line)
				} else {
					firstRow[key] = row.line
				}
			}
		}
	}
}

func listedMethodProblem(functions map[string]packageFunction, sending map[string]string, section, name string) string {
	fn, isMethod := functions["Client."+name]
	file, sends := sending[name]
	switch {
	case !isMethod:
		return fmt.Sprintf("lists %s, but Client has no such method. Remove or rename it.", name)
	case !sends:
		return fmt.Sprintf("lists Client.%s, but it sends no request. Remove it from the row.", name)
	case file != section:
		return fmt.Sprintf("lists Client.%s in the section of %s, but %s declares it. Move it.", name, section, fn.file)
	}
	return ""
}

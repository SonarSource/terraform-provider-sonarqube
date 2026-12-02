package provider

import (
	"fmt"
	"strings"
	"testing"
)

// productPrefixes gives the package that each type name prefix requires. See
// "Names" in AGENTS.md. A name without one of these prefixes is shared.
var productPrefixes = []struct{ prefix, pkg string }{
	{"sonarqube_cloud_", "cloud"},
	{"sonarqube_server_", "server"},
}

// expectedNames gives the package that the type name requires, and the name
// without its product prefix, such as "organization" for
// sonarqube_cloud_organization.
func expectedNames(typeName string) (pkg, name string) {
	for _, p := range productPrefixes {
		if name, ok := strings.CutPrefix(typeName, p.prefix); ok {
			return p.pkg, name
		}
	}
	return "shared", strings.TrimPrefix(typeName, "sonarqube_")
}

// sameName compares a Go name with a snake case name. It ignores the case, so
// that GitLab matches gitlab.
func sameName(goName, snakeName string) bool {
	return strings.EqualFold(goName, strings.ReplaceAll(snakeName, "_", ""))
}

// The type name gives the package, the constructor and the file, so that a
// reader finds the code from the name. See "Names" in AGENTS.md. The Go type
// is not checked: one type can serve more than one type name, such as
// organizationDefaultResource.
func TestTypeNamesMatchTheirCode(t *testing.T) {
	t.Parallel()

	for _, r := range registeredTypes(t) {
		for _, problem := range nameProblems(r) {
			t.Errorf("%v: %s See \"Names\" in AGENTS.md.", r.typeKey, problem)
		}
	}
}

func nameProblems(r registeredType) []string {
	pkg, name := expectedNames(r.name)
	if r.pkg != pkg {
		return []string{fmt.Sprintf("the provider registers %s.%s, but the name requires package %s.", r.pkg, r.constructor, pkg)}
	}

	var problems []string
	snake := name + "_resource"
	if r.dataSource {
		snake = name + "_data_source"
	}
	if want := "New" + snake; !sameName(r.constructor, want) {
		problems = append(problems, fmt.Sprintf("rename the constructor %s to New%s%s.", r.constructor, camel(name), r.kind()))
	}
	if want := snake + ".go"; r.file != want {
		problems = append(problems, fmt.Sprintf("move %s from %s to %s.", r.constructor, r.file, want))
	}
	return problems
}

// camel gives "OrganizationBinding" for "organization_binding".
func camel(snake string) string {
	var b strings.Builder
	for word := range strings.SplitSeq(snake, "_") {
		if word != "" {
			b.WriteString(strings.ToUpper(word[:1]) + word[1:])
		}
	}
	return b.String()
}

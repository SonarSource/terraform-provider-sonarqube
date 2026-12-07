package acctest

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider"
)

const sweepOrganizationUUID = "00000000-0000-4000-8000-000000000001"

// sweepPortfolios holds the portfolio list of each enterprise. Only the
// enterprise e2 has portfolios.
var sweepPortfolios = map[string]string{
	"e1": `{"portfolios":[],"page":{"total":0}}`,
	"e2": `{"portfolios":[{"id":"pf1","name":"tf-acc-test-1"},{"id":"pf2","name":"customer portfolio"}],"page":{"total":2}}`,
}

// serveSweepEnterprises answers the enterprise and portfolio API, and
// records each deletion. It reports false for a request that it does not
// know, which the caller reports as unexpected.
func serveSweepEnterprises(w http.ResponseWriter, r *http.Request, deleted *[]string) bool {
	path, method := r.URL.Path, r.Method
	switch {
	case path == "/enterprises/enterprises" && method == http.MethodGet:
		fmt.Fprint(w, `[{"id":"e1","key":"tf-acc-test-ent-1"},{"id":"e2","key":"customer-enterprise"}]`)
	case strings.HasPrefix(path, "/enterprises/enterprises/") && method == http.MethodDelete:
		*deleted = append(*deleted, "enterprise "+strings.TrimPrefix(path, "/enterprises/enterprises/"))
		w.WriteHeader(http.StatusNoContent)
	case strings.HasPrefix(path, "/enterprises/enterprises/") && method == http.MethodGet:
		w.WriteHeader(http.StatusNotFound)
	case path == "/enterprises/portfolios" && method == http.MethodGet:
		fmt.Fprint(w, sweepPortfolios[r.Form.Get("enterpriseId")])
	case strings.HasPrefix(path, "/enterprises/portfolios/") && method == http.MethodDelete:
		*deleted = append(*deleted, "portfolio "+strings.TrimPrefix(path, "/enterprises/portfolios/"))
		w.WriteHeader(http.StatusNoContent)
	default:
		return false
	}
	return true
}

// sweepServer answers the reads of the sweepers with one item that has the
// prefix and one that does not, and records each deletion.
func sweepServer(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		r.ParseForm()
		switch {
		case r.URL.Path == "/authentication/token-definitions":
			if slices.Contains(deleted, "token token-1") {
				fmt.Fprintf(w, `{"tokenDefinitions":[{"id":"token-2","organizationId":%q,"name":"customer-token"}],"page":{"total":1}}`, sweepOrganizationUUID)
			} else {
				fmt.Fprintf(w, `{"tokenDefinitions":[{"id":"token-1","organizationId":%q,"name":"tf-acc-test-1"},{"id":"token-2","organizationId":%q,"name":"customer-token"}],"page":{"total":2}}`, sweepOrganizationUUID, sweepOrganizationUUID)
			}
		case r.URL.Path == "/authentication/token-definitions/token-1" && r.Method == http.MethodDelete:
			deleted = append(deleted, "token token-1")
			w.WriteHeader(http.StatusNoContent)
		case strings.HasPrefix(r.URL.Path, "/enterprises/") && serveSweepEnterprises(w, r, &deleted):
		case r.URL.Path == "/api/organizations/search":
			fmt.Fprint(w, `{"organizations":[{"key":"tf-acc-test-1"},{"key":"customer-org"}],"paging":{"total":2}}`)
		case r.URL.Path == "/api/organizations/delete":
			deleted = append(deleted, "organization "+r.Form.Get("organization"))
		case r.URL.Path == "/organizations/organizations":
			fmt.Fprintf(w, `[{"key":"shared","uuidV4":%q,"defaultQualityGateUuid":"default-gate"}]`, sweepOrganizationUUID)
		case r.URL.Path == "/api/projects/search":
			fmt.Fprint(w, `{"components":[{"key":"tf-acc-test-1"},{"key":"customer_tf-acc-test-1"}],"paging":{"total":2}}`)
		case r.URL.Path == "/api/projects/delete":
			deleted = append(deleted, "project "+r.Form.Get("project"))
		case r.URL.Path == "/users/groups" && r.Method == http.MethodGet:
			fmt.Fprint(w, `{"groups":[{"id":"g1","name":"tf-acc-test-1"},{"id":"g2","name":"Owners"}],"page":{"total":2}}`)
		case strings.HasPrefix(r.URL.Path, "/users/groups/") && r.Method == http.MethodDelete:
			deleted = append(deleted, "group "+strings.TrimPrefix(r.URL.Path, "/users/groups/"))
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/api/qualityprofiles/search":
			fmt.Fprint(w, `{"profiles":[{"key":"p1","name":"tf-acc-test-1"},{"key":"p2","name":"Sonar way core","language":"java","isBuiltIn":true},`+
				`{"key":"p3","name":"customer profile"},{"key":"p4","name":"tf-acc-test-default","language":"java","isDefault":true,"parentKey":"p5"},`+
				`{"key":"p5","name":"tf-acc-test-parent-of-default"},`+
				`{"key":"p6","name":"tf-acc-test-parent"},{"key":"p7","name":"customer child","parentKey":"p6"},`+
				`{"key":"p8","name":"tf-acc-test-grandparent"},{"key":"p9","name":"tf-acc-test-middle","parentKey":"p8"},`+
				`{"key":"p10","name":"customer grandchild","parentKey":"p9"},`+
				`{"key":"p11","name":"Sonar way","language":"java","isBuiltIn":true},`+
				`{"key":"p12","name":"tf-acc-test-extended-default","language":"py","isDefault":true},`+
				`{"key":"p13","name":"customer py child","language":"py","parentKey":"p12"},`+
				`{"key":"p14","name":"Sonar way","language":"py","isBuiltIn":true}]}`)
		case r.URL.Path == "/api/qualityprofiles/set_default":
			deleted = append(deleted, "default profile "+r.Form.Get("key"))
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/api/qualityprofiles/delete":
			deleted = append(deleted, "profile "+r.Form.Get("key"))
		case r.URL.Path == "/quality-gates/quality-gates" && r.Method == http.MethodGet:
			fmt.Fprint(w, `{"qualityGates":[{"id":"q1","name":"tf-acc-test-1"},{"id":"q2","name":"Sonar way","builtIn":true},`+
				`{"id":"q3","name":"customer gate"},{"id":"default-gate","name":"tf-acc-test-default"}],"page":{"total":4}}`)
		case strings.HasPrefix(r.URL.Path, "/quality-gates/quality-gates/") && r.Method == http.MethodDelete:
			deleted = append(deleted, "gate "+strings.TrimPrefix(r.URL.Path, "/quality-gates/quality-gates/"))
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(deleted)
	}
}

func setSweepEnvironment(t *testing.T, srv *httptest.Server) {
	t.Helper()
	t.Setenv(provider.EnvURL, srv.URL)
	t.Setenv(provider.EnvAPIURL, srv.URL)
	t.Setenv(provider.EnvToken, "test-token")
	t.Setenv(EnvTestOrganization, "shared")
	t.Setenv(EnvAllowedHosts, "")
}

// The defaults have the prefix too, but the server cannot delete them. A
// default quality profile with the prefix first gives its place to the
// built-in Sonar way profile, so it and its parent go. A default that a
// profile without the prefix extends keeps its place. A key
// that holds the prefix but does not start with it stays. A quality profile
// with the prefix stays when a default profile or a profile without the
// prefix extends it, also through a profile between them, because its delete
// deletes its descendants.
func TestSweepersDeleteOnlyWhatHasThePrefix(t *testing.T) {
	srv, deleted := sweepServer(t)
	setSweepEnvironment(t, srv)

	for _, s := range sweepers {
		if err := s.run(t.Context()); err != nil {
			t.Errorf("%s: %v", s.name, err)
		}
	}

	got := deleted()
	slices.Sort(got)
	want := []string{"default profile p11", "enterprise e1", "gate q1", "group g1", "organization tf-acc-test-1",
		"portfolio pf1", "profile p1", "profile p4", "profile p5", "project tf-acc-test-1", "token token-1"}
	if !slices.Equal(got, want) {
		t.Errorf("deleted %v, want %v", got, want)
	}
}

func TestSweepersRefuseAnUnsafeTarget(t *testing.T) {
	srv, deleted := sweepServer(t)
	setSweepEnvironment(t, srv)
	t.Setenv(provider.EnvURL, "https://sonarcloud.io")

	if err := sweeperNamed(t, "sonarqube_cloud_organization").run(t.Context()); err == nil || !strings.Contains(err.Error(), "production") {
		t.Errorf("err = %v, want the production refusal", err)
	}
	if got := deleted(); len(got) != 0 {
		t.Errorf("deleted %v", got)
	}
}

func TestSweepersRefuseAnUnsafeAPIAddress(t *testing.T) {
	srv, deleted := sweepServer(t)
	setSweepEnvironment(t, srv)
	t.Setenv(provider.EnvAPIURL, "https://api.sonarcloud.io")

	for _, s := range sweepers {
		if err := s.run(t.Context()); err == nil || !strings.Contains(err.Error(), provider.EnvAPIURL) {
			t.Errorf("%s: err = %v, want the refusal of the v2 address", s.name, err)
		}
	}
	if got := deleted(); len(got) != 0 {
		t.Errorf("deleted %v", got)
	}
}

func TestOrganizationSweeperKeepsTheSharedOrganization(t *testing.T) {
	srv, deleted := sweepServer(t)
	setSweepEnvironment(t, srv)
	t.Setenv(EnvTestOrganization, "tf-acc-test-1")

	if err := sweeperNamed(t, "sonarqube_cloud_organization").run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := deleted(); len(got) != 0 {
		t.Errorf("deleted %v, want nothing", got)
	}
}

func TestSweepersNeedTheSharedOrganization(t *testing.T) {
	srv, _ := sweepServer(t)
	setSweepEnvironment(t, srv)
	t.Setenv(EnvTestOrganization, "")

	if err := sweeperNamed(t, "sonarqube_project").run(t.Context()); err == nil || !strings.Contains(err.Error(), EnvTestOrganization) {
		t.Errorf("err = %v, want a message that names %s", err, EnvTestOrganization)
	}
}

func sweeperNamed(t *testing.T, name string) sweeper {
	t.Helper()
	i := slices.IndexFunc(sweepers, func(s sweeper) bool { return s.name == name })
	if i < 0 {
		t.Fatalf("no sweeper %s", name)
	}
	return sweepers[i]
}

func TestAncestorsOfWalksUpTheParents(t *testing.T) {
	t.Parallel()
	got := ancestorsOf([]client.QualityProfile{
		{Key: "root"}, {Key: "middle", ParentKey: "root"}, {Key: "kept", ParentKey: "middle", IsDefault: true},
		{Key: "other", ParentKey: "root"}, {Key: "unrelated"},
	}, func(profile client.QualityProfile) bool { return profile.IsDefault })
	if want := map[string]bool{"middle": true, "root": true}; !maps.Equal(got, want) {
		t.Errorf("ancestors = %v, want %v", got, want)
	}
}

func TestBuiltInDefaultsPreferSonarWay(t *testing.T) {
	t.Parallel()
	profiles := []client.QualityProfile{
		{Key: "py-way", Name: "Sonar way", Language: "py", IsBuiltIn: true},
		{Key: "core", Name: "Sonar way core", Language: "java", IsBuiltIn: true},
		{Key: "custom", Name: "Sonar way", Language: "java"},
		{Key: "comprehensive", Name: "Sonar way comprehensive", Language: "java", IsBuiltIn: true},
	}
	keys := func(profiles []client.QualityProfile) []string {
		var keys []string
		for _, profile := range profiles {
			keys = append(keys, profile.Key)
		}
		return keys
	}
	for language, want := range map[string][]string{"java": {"comprehensive", "core"}, "py": {"py-way"}, "go": nil} {
		if got := keys(builtInDefaults(profiles, language)); !slices.Equal(got, want) {
			t.Errorf("%s: built-in defaults = %v, want %v", language, got, want)
		}
	}
}

// When the server refuses a built-in profile, the next one takes the place. A
// default that keeps its place is not replaced.
func TestReplaceTestDefaultsTriesTheNextBuiltIn(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		refused      []string
		wantTried    []string
		wantReplaced bool
	}{
		"first refused": {refused: []string{"misra"}, wantTried: []string{"misra", "core"}, wantReplaced: true},
		"all refused":   {refused: []string{"misra", "core"}, wantTried: []string{"misra", "core"}, wantReplaced: false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var tried []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					t.Error(err)
				}
				if r.Method != http.MethodPost || r.URL.Path != "/api/qualityprofiles/set_default" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				key := r.Form.Get("key")
				tried = append(tried, key)
				if slices.Contains(test.refused, key) {
					w.WriteHeader(http.StatusForbidden)
					fmt.Fprint(w, `{"errors":[{"msg":"Enterprise MISRA rules require a MISRA entitlement"}]}`)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			t.Cleanup(srv.Close)
			c := client.New(client.Config{URL: srv.URL, APIURL: srv.URL, Token: "test-token", Product: client.ProductCloud})
			profiles := []client.QualityProfile{
				{Key: "misra", Name: "Sonar MISRA", Language: "cpp", IsBuiltIn: true},
				{Key: "core", Name: "Sonar way core", Language: "cpp", IsBuiltIn: true},
				{Key: "test", Name: KeyPrefix + "default", Language: "cpp", IsDefault: true},
			}
			replaced := replaceTestDefaults(t.Context(), c, "shared", profiles, nil)
			if !slices.Equal(tried, test.wantTried) || replaced["test"] != test.wantReplaced {
				t.Errorf("tried %v, replaced %v; want %v, %v", tried, replaced, test.wantTried, test.wantReplaced)
			}
		})
	}
}

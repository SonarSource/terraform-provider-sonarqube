package client

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGetOrganizationRemediationAgent(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != remediationAgentPath+"organization-id" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q, want a bearer token", got)
		}
		// Fields that the provider does not read are ignored.
		w.Write([]byte(`{"id":"config-id","otherSetting":{"enabled":true},"codeReviewAgent":{
			"organizationEligible":true,"prWorkflowEnabled":true,"enabled":true,"delegateIssuesEnabled":false,"otherField":true}}`))
	}))
	defer srv.Close()

	got, err := newTestClient(srv).GetOrganizationRemediationAgent(t.Context(), "organization-id")
	if err != nil {
		t.Fatal(err)
	}
	want := RemediationAgentSettings{Eligible: true, PullRequestRemediation: true, ManualRemediation: false}
	if got != want {
		t.Errorf("settings = %+v, want %+v", got, want)
	}
}

// The pull request setting is read from prWorkflowEnabled, and from enabled,
// its deprecated name, when the answer has only that one.
func TestGetOrganizationRemediationAgentPullRequestField(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		fields string
		want   bool
	}{
		{"new field wins", `"prWorkflowEnabled":true,"enabled":false`, true},
		{"new field only", `"prWorkflowEnabled":false`, false},
		{"deprecated field only", `"enabled":true`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Write([]byte(`{"codeReviewAgent":{"organizationEligible":true,` + tc.fields + `}}`))
			}))
			defer srv.Close()

			got, err := newTestClient(srv).GetOrganizationRemediationAgent(t.Context(), "organization-id")
			if err != nil {
				t.Fatal(err)
			}
			if got.PullRequestRemediation != tc.want {
				t.Errorf("pull request remediation = %t, want %t", got.PullRequestRemediation, tc.want)
			}
		})
	}
}

// An answer without the pull request setting is an error, not a false that
// would show a change in each plan.
func TestGetOrganizationRemediationAgentMissingPullRequestField(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"no agent":         `{"id":"config-id"}`,
		"no pull requests": `{"codeReviewAgent":{"organizationEligible":true,"delegateIssuesEnabled":false}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Write([]byte(body))
			}))
			defer srv.Close()

			if _, err := newTestClient(srv).GetOrganizationRemediationAgent(t.Context(), "organization-id"); err == nil {
				t.Error("no error for an answer without the pull request setting")
			}
		})
	}
}

// The other fields missing from the answer read as false.
func TestGetOrganizationRemediationAgentMissingFields(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"codeReviewAgent":{"prWorkflowEnabled":true}}`))
	}))
	defer srv.Close()

	got, err := newTestClient(srv).GetOrganizationRemediationAgent(t.Context(), "organization-id")
	if err != nil {
		t.Fatal(err)
	}
	if got != (RemediationAgentSettings{PullRequestRemediation: true}) {
		t.Errorf("settings = %+v, want eligible and manual false", got)
	}
}

func TestUpdateOrganizationRemediationAgent(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		change RemediationAgentChange
		want   string
	}{
		{"both", RemediationAgentChange{PullRequestRemediation: new(true), ManualRemediation: new(false)},
			`{"codeReviewAgent":{"enabled":true,"delegateIssuesEnabled":false}}`},
		{"pull requests only", RemediationAgentChange{PullRequestRemediation: new(false)},
			`{"codeReviewAgent":{"enabled":false}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(expectRemediationAgentPatch(t, tc.want))
			defer srv.Close()

			if err := newTestClient(srv).UpdateOrganizationRemediationAgent(t.Context(), "organization-id", tc.change); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestUpdateOrganizationRemediationAgentNotEligible(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"message":"forbidden"}`))
	}))
	defer srv.Close()

	err := newTestClient(srv).UpdateOrganizationRemediationAgent(t.Context(), "organization-id",
		RemediationAgentChange{PullRequestRemediation: new(true)})
	if !IsStatus(err, http.StatusForbidden) {
		t.Errorf("error = %v, want a 403", err)
	}
}

// expectRemediationAgentPatch answers a patch of the organization
// configuration and fails the test unless its JSON body is want.
func expectRemediationAgentPatch(t *testing.T, want string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != remediationAgentPath+"organization-id" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		body, _ := io.ReadAll(r.Body)
		if got := mustCompact(t, string(body)); got != mustCompact(t, want) {
			t.Errorf("body = %s, want %s", got, want)
		}
		w.Write([]byte(`{}`))
	}
}

// mustCompact re-encodes a JSON text with sorted keys and no spaces, as
// json.Marshal of a decoded value gives it.
func mustCompact(t *testing.T, text string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

package shared

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/client"
	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/providertest"
)

// newWrappedEditorResource builds a qualityProfileEditorResource whose client
// talks to a server that handler serves directly, instead of the server that
// newFakeEditors starts. The tests use this to answer one call differently
// from the fake, or to change the fake between two calls that the resource
// makes in a row.
func newWrappedEditorResource(t *testing.T, handler http.HandlerFunc) *qualityProfileEditorResource {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &qualityProfileEditorResource{client: providertest.NewCloudClient(srv)}
}

// A profile that still has the name and the language that the removal call
// used, and no right left on it, is the ordinary success: nothing to retry.
func TestQualityProfileEditorVerifyRemovedAlreadyGoneAndNameMatches(t *testing.T) {
	t.Parallel()
	_, r := newFakeEditors(t)
	editor := editorModel("custom", "devs", "").editor()
	if err := r.verifyEditorRemoved(t.Context(), "my-org", "custom", "Back/end", "java", editor); err != nil {
		t.Fatalf("verifyEditorRemoved = %v, want nil", err)
	}
}

// A profile that is gone by the time of the read has no right left to take,
// which is success, not an error about a missing profile.
func TestQualityProfileEditorVerifyRemovedProfileGone(t *testing.T) {
	t.Parallel()
	f, r := newFakeEditors(t)
	delete(f.profiles, "custom")
	editor := editorModel("custom", "devs", "").editor()
	if err := r.verifyEditorRemoved(t.Context(), "my-org", "custom", "Back/end", "java", editor); err != nil {
		t.Fatalf("verifyEditorRemoved = %v, want nil for a profile that is gone", err)
	}
}

// An organization that is gone by the time of the read also has no right
// left to take.
func TestQualityProfileEditorVerifyRemovedOrganizationGone(t *testing.T) {
	t.Parallel()
	f, r := newFakeEditors(t)
	f.organizationGone = true
	editor := editorModel("custom", "devs", "").editor()
	if err := r.verifyEditorRemoved(t.Context(), "my-org", "custom", "Back/end", "java", editor); err != nil {
		t.Fatalf("verifyEditorRemoved = %v, want nil for a gone organization", err)
	}
}

// A usedName that does not match the profile with the key means that the
// removal call, which names a profile by its name and its language, did not
// necessarily reach the tracked profile. verifyEditorRemoved reports this as
// an error that wraps client.ErrNotFound, so that withProfile retries the
// whole call with the name that is current now.
func TestQualityProfileEditorVerifyRemovedNameChanged(t *testing.T) {
	t.Parallel()
	_, r := newFakeEditors(t)
	editor := editorModel("custom", "devs", "").editor()
	err := r.verifyEditorRemoved(t.Context(), "my-org", "custom", "Old name", "java", editor)
	if err == nil {
		t.Fatal("want an error when the name does not match")
	}
	if !errors.Is(err, client.ErrNotFound) {
		t.Errorf("err = %v, want it to wrap client.ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "changed its name or its language") {
		t.Errorf("err = %q, want it to mention the name or the language", err.Error())
	}
}

// A usedLanguage that does not match the profile with the key, even with a
// matching name, is the same kind of mismatch as a changed name.
func TestQualityProfileEditorVerifyRemovedLanguageChanged(t *testing.T) {
	t.Parallel()
	_, r := newFakeEditors(t)
	editor := editorModel("custom", "devs", "").editor()
	err := r.verifyEditorRemoved(t.Context(), "my-org", "custom", "Back/end", "kotlin", editor)
	if err == nil {
		t.Fatal("want an error when the language does not match")
	}
	if !errors.Is(err, client.ErrNotFound) {
		t.Errorf("err = %v, want it to wrap client.ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "changed its name or its language") {
		t.Errorf("err = %q, want it to mention the name or the language", err.Error())
	}
}

// When the editor still has the right on the profile with the key after the
// removal call reported success, verifyEditorRemoved must not call that a
// success: it reports an error that wraps client.ErrNotFound, so that
// withProfile retries the removal.
func TestQualityProfileEditorVerifyRemovedRightStillThere(t *testing.T) {
	t.Parallel()
	f, r := newFakeEditors(t)
	f.editors["custom"] = map[string]bool{"group:devs": true}
	editor := editorModel("custom", "devs", "").editor()
	err := r.verifyEditorRemoved(t.Context(), "my-org", "custom", "Back/end", "java", editor)
	if err == nil {
		t.Fatal("want an error when the editor still has the right")
	}
	if !errors.Is(err, client.ErrNotFound) {
		t.Errorf("err = %v, want it to wrap client.ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "still has the right") {
		t.Errorf("err = %q, want it to mention that the right is still there", err.Error())
	}
}

// An organization that disappears only for the editor calls, after the first
// read of the profile already succeeded, makes HasQualityProfileEditor
// answer a ScopeNotFoundError that matches client.ErrOrganizationNotFound.
// verifyEditorRemoved returns it as is.
func TestQualityProfileEditorVerifyRemovedOrganizationGoneDuringEditorSearch(t *testing.T) {
	t.Parallel()
	f, r := newFakeEditors(t)
	f.organizationGone, f.editorCallsOnly = true, true
	editor := editorModel("custom", "devs", "").editor()
	err := r.verifyEditorRemoved(t.Context(), "my-org", "custom", "Back/end", "java", editor)
	if err == nil {
		t.Fatal("want an error when the organization disappears during the editor search")
	}
	if !errors.Is(err, client.ErrOrganizationNotFound) {
		t.Errorf("err = %v, want it to wrap client.ErrOrganizationNotFound", err)
	}
}

// A plain 400 from the first read of the profile is neither a missing
// profile nor a missing organization. verifyEditorRemoved returns it as is,
// and a caller must not take it for either of those.
func TestQualityProfileEditorVerifyRemovedPlainAPIError(t *testing.T) {
	t.Parallel()
	r := newWrappedEditorResource(t, func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/search") {
			writeError(w, http.StatusBadRequest, "boom")
			return
		}
		writeError(w, http.StatusNotFound, "unexpected call in this test")
	})
	editor := editorModel("custom", "devs", "").editor()
	err := r.verifyEditorRemoved(t.Context(), "my-org", "custom", "Back/end", "java", editor)
	if err == nil {
		t.Fatal("want an error for a plain 400")
	}
	if errors.Is(err, client.ErrNotFound) {
		t.Errorf("err = %v, must not wrap client.ErrNotFound", err)
	}
	if errors.Is(err, client.ErrOrganizationNotFound) {
		t.Errorf("err = %v, must not wrap client.ErrOrganizationNotFound", err)
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %q, want it to keep the server message", err.Error())
	}
}

// A rename that happens while HasQualityProfileEditor runs, between the
// first read of the profile and the second one, must still be caught by the
// second read: verifyEditorRemoved reads the profile by its key once more
// after it finds no right, in case the name moved again while that search
// ran.
func TestQualityProfileEditorVerifyRemovedRenameDuringEditorSearch(t *testing.T) {
	t.Parallel()
	f, _ := newFakeEditors(t)
	r := newWrappedEditorResource(t, func(w http.ResponseWriter, req *http.Request) {
		f.serve(w, req)
		if strings.HasSuffix(req.URL.Path, "/search_groups") {
			f.profiles["custom"].name = "Moved"
		}
	})
	editor := editorModel("custom", "devs", "").editor()
	err := r.verifyEditorRemoved(t.Context(), "my-org", "custom", "Back/end", "java", editor)
	if err == nil {
		t.Fatal("want an error when the profile is renamed during the editor search")
	}
	if !errors.Is(err, client.ErrNotFound) {
		t.Errorf("err = %v, want it to wrap client.ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "changed its name or its language") {
		t.Errorf("err = %q, want it to mention the name or the language", err.Error())
	}
}

// Delete must not report success when RemoveQualityProfileEditor answers
// success but the right actually stays on the tracked profile, for example
// because the removal reached a different profile by name. withProfile
// retries verifyEditorRemoved's error once, and on the second try it gives
// up and reports an error that keeps the state, instead of reporting
// success while the editor keeps the right.
func TestQualityProfileEditorDeleteReportsRightStillThereAfterFakeRemoval(t *testing.T) {
	t.Parallel()
	f, r := newFakeEditors(t)
	create := createEditor(t, r, editorModel("custom", "devs", ""))
	if create.Diagnostics.HasError() {
		t.Fatal(create.Diagnostics)
	}

	r2 := newWrappedEditorResource(t, func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/remove_group") {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		f.serve(w, req)
	})

	resp := &resource.DeleteResponse{State: create.State}
	r2.Delete(t.Context(), resource.DeleteRequest{State: create.State}, resp)
	providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "still has the right")
	if !f.editors["custom"]["group:devs"] {
		t.Error("the editor lost the right, although the remove call never really removed it from the fake")
	}
}

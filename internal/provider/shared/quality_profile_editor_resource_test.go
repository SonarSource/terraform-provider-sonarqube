package shared

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/SonarSource/terraform-provider-sonarqube/internal/provider/providertest"
)

func qualityProfileEditorSchema(t *testing.T) schema.Schema {
	t.Helper()
	resp := &resource.SchemaResponse{}
	NewQualityProfileEditorResource().Schema(t.Context(), resource.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	return resp.Schema
}

func TestQualityProfileEditorResourceSchema(t *testing.T) {
	t.Parallel()
	s := qualityProfileEditorSchema(t)
	if err := s.ValidateImplementation(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"organization", "quality_profile_key"} {
		if !s.Attributes[name].IsRequired() {
			t.Errorf("%s must be required", name)
		}
	}
	for _, name := range []string{"group_name", "login"} {
		if !s.Attributes[name].IsOptional() {
			t.Errorf("%s must be optional", name)
		}
	}
	if !providertest.ValidateString(t, s, "quality_profile_key", "a/b").HasError() {
		t.Error("a profile key with / was accepted, but the import ID cannot hold it")
	}
}

// fakeProfile is a quality profile of the fake. key is its own key in
// fakeEditors.profiles, copied there so that the fake can find a profile by
// its key as fast as by its name and language, and so that the right that
// editors map holds stays with the profile when a test renames it.
type fakeProfile struct {
	key            string
	name, language string
	builtIn        bool
}

// fakeEditors serves the profiles of the organization my-org and their
// editors. Like the server, the editor web services name a profile by its name
// and language, the searches filter with q on a part of the name or login
// without regard to case, and the writes do nothing when nothing changes. The
// right of an editor belongs to the profile, not to its name, so editors maps
// a profile key to its editors, and a rename alone never moves a right from
// one bucket to another.
type fakeEditors struct {
	profiles map[string]*fakeProfile
	groups   map[string]bool
	users    map[string]bool
	// editors maps a profile key to its editors, as "group:<name>" or
	// "user:<login>".
	editors map[string]map[string]bool
	// renameAfterLookup renames the profile "custom" after each of the next
	// profile searches, to the next name, as someone could do between two
	// calls.
	renameAfterLookup []string
	// swapRace controls a race between two custom profiles of the same
	// language, "custom" and "custom2": after a profile search answers, a
	// positive swapRace swaps their names once and then counts down, and a
	// negative swapRace keeps swapping after every future search. This
	// models an editor who holds the right on both profiles and renames them
	// between a lookup and the call that follows it, so that the call
	// reaches the wrong profile.
	swapRace int
	// swapCount makes each name that swapRace gives the tracked profile
	// unique, so that a test can tell the identities apart.
	swapCount int
	// organizationGone makes each call answer that my-org does not exist.
	// editorCallsOnly limits this to the editor calls, as if the organization
	// was deleted after the lookup of the profile.
	organizationGone, editorCallsOnly bool
	// planRefused makes the editor writes answer 403 and the searches answer
	// an empty list, as on a plan without editors.
	planRefused bool
}

func newFakeEditors(t *testing.T) (*fakeEditors, *qualityProfileEditorResource) {
	t.Helper()
	f := &fakeEditors{
		profiles: map[string]*fakeProfile{
			"custom":  {name: "Back/end", language: "java"},
			"custom2": {name: "Frontend", language: "java"},
			"core":    {name: "Sonar way", language: "java", builtIn: true},
		},
		groups:  map[string]bool{"devs": true, "devs-old": true},
		users:   map[string]bool{"alice@github": true, "alice@github-2": true},
		editors: map[string]map[string]bool{},
	}
	for key, p := range f.profiles {
		p.key = key
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, &qualityProfileEditorResource{client: providertest.NewCloudClient(srv)}
}

// swap gives the profile "custom2" the current name of "custom", and gives
// "custom" a new, unique name, as if an editor of both profiles renamed them
// between a lookup of "custom" and the call that follows it.
func (f *fakeEditors) swap() {
	f.swapCount++
	tracked, other := f.profiles["custom"], f.profiles["custom2"]
	oldName := tracked.name
	tracked.name = fmt.Sprintf("%s (race %d)", oldName, f.swapCount)
	other.name = oldName
}

func (f *fakeEditors) serve(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	action := strings.TrimPrefix(r.URL.Path, "/api/qualityprofiles/")
	if organization := r.Form.Get("organization"); organization != "my-org" ||
		(f.organizationGone && (action != "search" || !f.editorCallsOnly)) {
		writeError(w, http.StatusNotFound, "No organization with key '"+organization+"'")
		return
	}
	if action == "search" {
		f.searchProfiles(w)
		return
	}
	profile := f.find(r.Form.Get("qualityProfile"), r.Form.Get("language"))
	if profile == nil {
		writeError(w, http.StatusNotFound, "Quality Profile for language '"+r.Form.Get("language")+"' and name '"+
			r.Form.Get("qualityProfile")+"' does not exist in organization 'my-org'")
		return
	}
	if profile.builtIn {
		writeError(w, http.StatusBadRequest, "Operation forbidden for built-in Quality Profile '"+profile.name+"' with language 'java'")
		return
	}
	editors := f.editorsOf(profile)
	if strings.HasPrefix(action, "search_") {
		f.search(w, r, editors, strings.TrimPrefix(action, "search_"))
		return
	}
	editor, ok := f.editor(w, r)
	if !ok {
		return
	}
	if strings.HasPrefix(action, "add_") {
		editors[editor] = true
	} else {
		delete(editors, editor)
	}
	w.WriteHeader(http.StatusNoContent)
}

// searchProfiles answers a profile search, and then runs the renames that a
// test asked for after a lookup.
func (f *fakeEditors) searchProfiles(w http.ResponseWriter) {
	profiles := []map[string]any{}
	for key, p := range f.profiles {
		profiles = append(profiles, map[string]any{"key": key, "name": p.name, "language": p.language, "isBuiltIn": p.builtIn})
	}
	writeJSON(w, map[string]any{"profiles": profiles})
	if len(f.renameAfterLookup) > 0 {
		f.profiles["custom"].name, f.renameAfterLookup = f.renameAfterLookup[0], f.renameAfterLookup[1:]
	}
	if f.swapRace != 0 {
		f.swap()
		if f.swapRace > 0 {
			f.swapRace--
		}
	}
}

func (f *fakeEditors) find(name, language string) *fakeProfile {
	for _, p := range f.profiles {
		if p.name == name && p.language == language {
			return p
		}
	}
	return nil
}

func (f *fakeEditors) editorsOf(p *fakeProfile) map[string]bool {
	if f.editors[p.key] == nil {
		f.editors[p.key] = map[string]bool{}
	}
	return f.editors[p.key]
}

// editor reads the group or the user of a write, and answers 404 when it does
// not exist. With planRefused, it answers 403 first.
func (f *fakeEditors) editor(w http.ResponseWriter, r *http.Request) (string, bool) {
	if f.planRefused {
		writeError(w, http.StatusForbidden, "This action is not allowed for your current subscription plan")
		return "", false
	}
	if group := r.Form.Get("group"); group != "" {
		if !f.groups[group] {
			writeError(w, http.StatusNotFound, "No group with name '"+group+"' in organization 'my-org'")
			return "", false
		}
		return "group:" + group, true
	}
	login := r.Form.Get("login")
	if !f.users[login] {
		writeError(w, http.StatusNotFound, "User with login '"+login+"' is not found'")
		return "", false
	}
	return "user:" + login, true
}

func (f *fakeEditors) search(w http.ResponseWriter, r *http.Request, editors map[string]bool, kind string) {
	if f.planRefused {
		editors = nil
	}
	field, prefix, nameKey := "groups", "group:", "name"
	if kind == "users" {
		field, prefix, nameKey = "users", "user:", "login"
	}
	q := strings.ToLower(r.Form.Get("q"))
	items := []map[string]any{}
	for editor := range editors {
		name, ok := strings.CutPrefix(editor, prefix)
		if ok && strings.Contains(strings.ToLower(name), q) {
			items = append(items, map[string]any{nameKey: name, "selected": true})
		}
	}
	writeJSON(w, map[string]any{"paging": map[string]any{"total": len(items)}, field: items})
}

func editorModel(key, group, login string) qualityProfileEditorResourceModel {
	m := qualityProfileEditorResourceModel{ID: types.StringUnknown(), Organization: types.StringValue("my-org"),
		QualityProfileKey: types.StringValue(key), GroupName: types.StringNull(), Login: types.StringNull()}
	if group != "" {
		m.GroupName = types.StringValue(group)
	}
	if login != "" {
		m.Login = types.StringValue(login)
	}
	return m
}

func createEditor(t *testing.T, r *qualityProfileEditorResource, model qualityProfileEditorResourceModel) *resource.CreateResponse {
	t.Helper()
	s := qualityProfileEditorSchema(t)
	plan := tfsdk.Plan{Schema: s, Raw: providertest.EmptyState(t, s).Raw}
	if diagnostics := plan.Set(t.Context(), &model); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	resp := &resource.CreateResponse{State: providertest.EmptyState(t, s)}
	r.Create(t.Context(), resource.CreateRequest{Plan: plan}, resp)
	return resp
}

func readEditor(t *testing.T, r *qualityProfileEditorResource, state tfsdk.State) tfsdk.State {
	t.Helper()
	resp := &resource.ReadResponse{State: state}
	r.Read(t.Context(), resource.ReadRequest{State: state}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	return resp.State
}

func deleteEditor(t *testing.T, r *qualityProfileEditorResource, state tfsdk.State) {
	t.Helper()
	resp := &resource.DeleteResponse{State: state}
	r.Delete(t.Context(), resource.DeleteRequest{State: state}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
}

func TestQualityProfileEditorResourceLifecycle(t *testing.T) {
	t.Parallel()
	t.Run("group", func(t *testing.T) {
		t.Parallel()
		checkEditorLifecycle(t, editorModel("custom", "devs", ""), "group:devs", "group:devs-old", "my-org/custom/group/devs")
	})
	t.Run("user", func(t *testing.T) {
		t.Parallel()
		checkEditorLifecycle(t, editorModel("custom", "", "alice@github"), "user:alice@github", "user:alice@github-2",
			"my-org/custom/user/alice@github")
	})
}

// checkEditorLifecycle creates the editor, renames the profile, removes the
// editor outside of Terraform, and deletes it. similar is an editor that the
// q filter also finds.
func checkEditorLifecycle(t *testing.T, model qualityProfileEditorResourceModel, editor, similar, id string) {
	f, r := newFakeEditors(t)
	create := createEditor(t, r, model)
	if create.Diagnostics.HasError() {
		t.Fatal(create.Diagnostics)
	}
	if !f.editors["custom"][editor] {
		t.Fatalf("editors = %v", f.editors)
	}
	if got := providertest.ReadModel[qualityProfileEditorResourceModel](t, create.State); got.ID.ValueString() != id {
		t.Errorf("id = %s", got.ID)
	}
	if !readEditor(t, r, create.State).Raw.Equal(create.State.Raw) {
		t.Error("the read changed the state")
	}

	// A rename does not break the resource: the right stays with the
	// profile, not with its old name.
	f.profiles["custom"].name = "Backend"
	editors := f.editors["custom"]
	if readEditor(t, r, create.State).Raw.IsNull() {
		t.Fatal("the read did not find the editor of the renamed profile")
	}

	// A similar editor that q also finds does not hide the removal.
	delete(editors, editor)
	editors[similar] = true
	if !readEditor(t, r, create.State).Raw.IsNull() {
		t.Error("the read did not remove the editor that was removed outside of Terraform")
	}

	editors[editor] = true
	deleteEditor(t, r, create.State)
	if editors[editor] || !editors[similar] {
		t.Errorf("editors = %v after the delete", editors)
	}
}

func TestQualityProfileEditorResourceCreateErrors(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		model qualityProfileEditorResourceModel
		want  string
	}{
		"built-in profile": {editorModel("core", "devs", ""), "a built-in profile cannot have editors"},
		"missing profile":  {editorModel("nope", "devs", ""), "No quality profile with this key is in the organization my-org"},
		"missing group":    {editorModel("custom", "nope", ""), "the group or the user was not found in the organization"},
		"missing user":     {editorModel("custom", "", "nope"), "the group or the user was not found in the organization"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, r := newFakeEditors(t)
			providertest.AssertDiagnosticsContain(t, createEditor(t, r, tt.model).Diagnostics, tt.want)
		})
	}
}

func TestQualityProfileEditorResourceGoneProfile(t *testing.T) {
	t.Parallel()
	f, r := newFakeEditors(t)
	create := createEditor(t, r, editorModel("custom", "devs", ""))
	if create.Diagnostics.HasError() {
		t.Fatal(create.Diagnostics)
	}
	delete(f.profiles, "custom")
	if !readEditor(t, r, create.State).Raw.IsNull() {
		t.Error("the read did not remove the editor of a deleted profile")
	}
	deleteEditor(t, r, create.State)
}

func TestQualityProfileEditorResourceDeleteOnRefusedPlan(t *testing.T) {
	t.Parallel()
	f, r := newFakeEditors(t)
	create := createEditor(t, r, editorModel("custom", "devs", ""))
	if create.Diagnostics.HasError() {
		t.Fatal(create.Diagnostics)
	}
	f.planRefused = true
	resp := &resource.DeleteResponse{State: create.State}
	r.Delete(t.Context(), resource.DeleteRequest{State: create.State}, resp)
	warnings := resp.Diagnostics.Warnings()
	if resp.Diagnostics.HasError() || len(warnings) != 1 ||
		!strings.Contains(warnings[0].Detail(), "Terraform removes the resource from the state") ||
		!strings.Contains(warnings[0].Detail(), "import the editor, and destroy it") {
		t.Fatalf("diagnostics = %v, want one warning that tells about the state", resp.Diagnostics)
	}
	if !f.editorsOf(f.profiles["custom"])["group:devs"] {
		t.Error("the fake lost the editor, so the test does not show a refused remove")
	}
	if !readEditor(t, r, create.State).Raw.IsNull() {
		t.Error("the refresh kept an editor that the search does not find")
	}
}

func TestQualityProfileEditorResourceImport(t *testing.T) {
	t.Parallel()
	f, r := newFakeEditors(t)
	f.groups["team/a"] = true
	f.editors["custom"] = map[string]bool{"group:team/a": true, "user:alice@github": true}
	s := qualityProfileEditorSchema(t)
	for id, want := range map[string]qualityProfileEditorResourceModel{
		"my-org/custom/group/team/a":      editorModel("custom", "team/a", ""),
		"my-org/custom/user/alice@github": editorModel("custom", "", "alice@github"),
	} {
		resp := &resource.ImportStateResponse{State: providertest.EmptyState(t, s)}
		r.ImportState(t.Context(), resource.ImportStateRequest{ID: id}, resp)
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		got := providertest.ReadModel[qualityProfileEditorResourceModel](t, readEditor(t, r, resp.State))
		want.ID = types.StringValue(id)
		if got != want {
			t.Errorf("%s: state = %+v, want %+v", id, got, want)
		}
	}
	for _, id := range []string{"my-org/custom/group", "my-org/custom/team/devs", "my-org//group/devs", "my-org/custom/user/", "My_Org/custom/group/devs"} {
		resp := &resource.ImportStateResponse{State: providertest.EmptyState(t, s)}
		r.ImportState(t.Context(), resource.ImportStateRequest{ID: id}, resp)
		providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "Invalid quality profile editor import ID")
	}
}

// A rename between the lookup of the profile and the editor call makes the
// name out of date. The resource reads the profile again and calls once more.
func TestQualityProfileEditorResourceRenameDuringCall(t *testing.T) {
	t.Parallel()
	f, r := newFakeEditors(t)
	create := createEditor(t, r, editorModel("custom", "devs", ""))
	if create.Diagnostics.HasError() {
		t.Fatal(create.Diagnostics)
	}
	f.renameAfterLookup = []string{"Renamed"}
	if !readEditor(t, r, create.State).Raw.Equal(create.State.Raw) {
		t.Error("the read did not find the editor after the rename")
	}

	f.renameAfterLookup = []string{"Renamed again"}
	deleteEditor(t, r, create.State)
	if f.editors["custom"]["group:devs"] {
		t.Error("the delete did not take the right after the rename")
	}
}

// When the name changes before each try, the call fails, and the read keeps
// the editor in the state.
func TestQualityProfileEditorResourceRenameDuringEachCall(t *testing.T) {
	t.Parallel()
	f, r := newFakeEditors(t)
	create := createEditor(t, r, editorModel("custom", "devs", ""))
	if create.Diagnostics.HasError() {
		t.Fatal(create.Diagnostics)
	}
	f.renameAfterLookup = []string{"First", "Second"}
	read := &resource.ReadResponse{State: create.State}
	r.Read(t.Context(), resource.ReadRequest{State: create.State}, read)
	providertest.AssertDiagnosticsContain(t, read.Diagnostics, "changed its name during the call")
	if read.State.Raw.IsNull() {
		t.Error("the read removed the editor")
	}

	f.renameAfterLookup = []string{"Third", "Fourth"}
	deleteResp := &resource.DeleteResponse{State: create.State}
	r.Delete(t.Context(), resource.DeleteRequest{State: create.State}, deleteResp)
	providertest.AssertDiagnosticsContain(t, deleteResp.Diagnostics, "changed its name during the call")
}

// An editor who holds the right on two profiles of the same language can
// rename the tracked one and give the second profile its old name between the
// lookup of Delete and the removal call. The removal then reaches the second
// profile, and the server answers success for it. Delete must not take that
// as proof that the right is gone from the tracked profile: it must read the
// tracked profile again by its key and check there.
func TestQualityProfileEditorResourceRenameRaceOnDelete(t *testing.T) {
	t.Parallel()

	// The race happens once: the retry that withProfile already has reaches
	// the tracked profile under its new name, and the right is really gone.
	t.Run("race happens once", func(t *testing.T) {
		t.Parallel()
		f, r := newFakeEditors(t)
		create := createEditor(t, r, editorModel("custom", "devs", ""))
		if create.Diagnostics.HasError() {
			t.Fatal(create.Diagnostics)
		}
		f.swapRace = 1
		deleteEditor(t, r, create.State)
		if f.editors["custom"]["group:devs"] {
			t.Error("the editor kept the right on the tracked profile, although the delete reported success")
		}
	})

	// The race happens on every lookup, so Delete can never confirm the
	// removal on the tracked profile. It must report an error and keep the
	// resource in the state, not report success while the right stays.
	t.Run("race happens on every lookup", func(t *testing.T) {
		t.Parallel()
		f, r := newFakeEditors(t)
		create := createEditor(t, r, editorModel("custom", "devs", ""))
		if create.Diagnostics.HasError() {
			t.Fatal(create.Diagnostics)
		}
		f.swapRace = -1
		resp := &resource.DeleteResponse{State: create.State}
		r.Delete(t.Context(), resource.DeleteRequest{State: create.State}, resp)
		providertest.AssertDiagnosticsContain(t, resp.Diagnostics, "changed its name during the call")
		if !f.editors["custom"]["group:devs"] {
			t.Error("the test does not show the race: the tracked profile already lost the right")
		}
	})
}

func TestQualityProfileEditorResourceMissingOrganization(t *testing.T) {
	t.Parallel()
	for name, editorCallsOnly := range map[string]bool{"before the lookup": false, "after the lookup": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, r := newFakeEditors(t)
			create := createEditor(t, r, editorModel("custom", "devs", ""))
			if create.Diagnostics.HasError() {
				t.Fatal(create.Diagnostics)
			}
			f.organizationGone, f.editorCallsOnly = true, editorCallsOnly

			providertest.AssertDiagnosticsContain(t, createEditor(t, r, editorModel("custom", "devs", "")).Diagnostics,
				"The organization my-org was not found")

			read := &resource.ReadResponse{State: create.State}
			r.Read(t.Context(), resource.ReadRequest{State: create.State}, read)
			if read.Diagnostics.HasError() || read.Diagnostics.WarningsCount() != 1 || !read.State.Raw.IsNull() {
				t.Errorf("read: diagnostics = %v, removed = %v, want one warning and a removed editor",
					read.Diagnostics, read.State.Raw.IsNull())
			}

			deleteEditor(t, r, create.State)
		})
	}
}

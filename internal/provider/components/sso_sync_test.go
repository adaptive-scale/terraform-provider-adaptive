package components

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	adaptive "github.com/adaptive-scale/terraform-provider-adaptive/internal/terraform-client"
	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

const syncPath = "/api/v1/terraform/sso-sync/"

func TestSSOSyncLifecycle(t *testing.T) {
	ctx := t.Context()
	resource := ResourceAdaptiveSSOSync()
	server := map[string]any{
		"providerId": "google-1", "providerType": "google", "loginEnabled": true,
		"autoSyncEnabled": true, "roleSyncEnabled": true, "groups": []any{},
	}
	requests := make(chan map[string]any, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET " + syncPath + "read/google-1":
		case "POST " + syncPath + "update/google-1":
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			requests <- req
			for key, value := range req {
				switch key {
				case "groups":
					groups := []any{}
					for _, id := range value.([]any) {
						groups = append(groups, map[string]any{"id": id, "name": "Team " + id.(string)})
					}
					server[key] = groups
				case "loginEnabled", "autoSyncEnabled", "roleSyncEnabled":
					server[key] = value
				}
			}
		case "POST " + syncPath + "delete/google-1":
			requests <- map[string]any{"delete": true}
			fmt.Fprint(w, `{"id":"google-1"}`)
			return
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		json.NewEncoder(w).Encode(server)
	}))
	defer srv.Close()
	client := adaptive.NewClient("", srv.URL)

	// Build SDK diffs with the raw configuration Terraform passes in the
	// plugin protocol. TestResourceDataRaw alone loses unset vs false.
	state := &terraform.InstanceState{Attributes: map[string]string{}}
	apply := func(fields map[string]cty.Value, expected string) {
		t.Helper()
		core := resource.CoreConfigSchema()
		fields["provider_id"] = cty.StringVal("google-1")
		for key, typ := range core.ImpliedType().AttributeTypes() {
			if _, ok := fields[key]; !ok {
				fields[key] = cty.NullVal(typ)
			}
		}
		state.RawConfig = cty.ObjectVal(fields)
		config := terraform.NewResourceConfigShimmed(state.RawConfig, core)
		diff, err := resource.Diff(ctx, state, config, client)
		if err != nil || diff == nil {
			t.Fatalf("plan failed: %v, diff = %#v", err, diff)
		}
		next, diags := resource.Apply(ctx, state, diff, client)
		if diags.HasError() || next == nil || next.ID != "google-1" {
			t.Fatalf("apply failed: %+v", diags)
		}
		state = next
		if expected == "" {
			if len(requests) != 0 {
				t.Fatal("omitting all settings must not write to the server")
			}
			return
		}
		var want map[string]any
		if err := json.Unmarshal([]byte(expected), &want); err != nil {
			t.Fatal(err)
		}
		if len(requests) != 1 {
			t.Fatalf("expected one update, got %d", len(requests))
		}
		if got := <-requests; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	selected := cty.SetVal([]cty.Value{cty.StringVal("b"), cty.StringVal("a")})
	apply(map[string]cty.Value{"groups": selected, "sync_on_apply": cty.False, "auto_sync_enabled": cty.False},
		`{"autoSyncEnabled":false,"groups":["a","b"],"syncNow":false}`)
	apply(map[string]cty.Value{"groups": selected, "sync_on_apply": cty.True, "role_sync_enabled": cty.False},
		`{"roleSyncEnabled":false,"groups":["a","b"],"syncNow":true}`)
	apply(map[string]cty.Value{"groups": selected, "auto_sync_enabled": cty.True},
		`{"autoSyncEnabled":true,"syncNow":true}`)
	apply(map[string]cty.Value{"groups": selected, "auto_sync_enabled": cty.False},
		`{"autoSyncEnabled":false,"syncNow":true}`)

	imported := resource.Data(nil)
	imported.SetId("google-1")
	_, err := resource.Importer.StateContext(ctx, imported, client)
	if err != nil {
		t.Fatal(err)
	}
	if diags := resource.ReadContext(ctx, imported, client); diags.HasError() {
		t.Fatal(diags)
	}
	if imported.Get("auto_sync_enabled") != false || imported.Get("role_sync_enabled") != false ||
		imported.Get("login_enabled") != true || imported.Get("provider_type") != "google" ||
		imported.Get("groups").(*schema.Set).Len() != 2 || imported.Get("group_names").(map[string]any)["a"] != "Team a" ||
		len(requests) != 0 {
		t.Fatal("import must read the persisted selection and flags without applying")
	}

	apply(map[string]cty.Value{"groups": cty.SetValEmpty(cty.String)}, `{"groups":[],"syncNow":true}`)
	apply(map[string]cty.Value{"groups": selected}, `{"groups":["a","b"],"syncNow":true}`)
	managed := resource.Data(state)
	apply(map[string]cty.Value{}, "")
	apply(map[string]cty.Value{"login_enabled": cty.False}, `{"loginEnabled":false,"syncNow":true}`)
	unmanaged := resource.Data(state)
	if diags := resource.DeleteContext(ctx, unmanaged, client); diags.HasError() || len(requests) != 0 {
		t.Fatalf("destroy touched an unmanaged selection: %+v", diags)
	}
	if diags := resource.DeleteContext(ctx, managed, client); diags.HasError() || len(requests) != 1 || (<-requests)["delete"] != true {
		t.Fatalf("destroy did not clear the managed selection: %+v", diags)
	}
}

func TestSSOSyncReadErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		missing bool
	}{
		{"missing integration", 404, `{"error":"sso provider not found"}`, true},
		{"older server", 404, "404 page not found", false},
		{"forbidden", 403, "", false},
		{"incomplete", 200, `{"providerId":"google-1"}`, false},
		{"different integration", 200, `{"providerId":"other","providerType":"google","loginEnabled":true,"autoSyncEnabled":false,"roleSyncEnabled":true,"groups":[]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			resource := ResourceAdaptiveSSOSync()
			d := resource.Data(nil)
			d.SetId("google-1")
			diags := resource.ReadContext(t.Context(), d, adaptive.NewClient("", srv.URL))
			if diags.HasError() == tc.missing || (d.Id() == "") != tc.missing {
				t.Fatalf("unexpected state after refresh, ID=%q diagnostics=%+v", d.Id(), diags)
			}
		})
	}
}

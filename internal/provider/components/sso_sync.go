package components

import (
	"context"
	"sort"

	adaptive "github.com/adaptive-scale/terraform-provider-adaptive/internal/terraform-client"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

func ResourceAdaptiveSSOSync() *schema.Resource {
	return &schema.Resource{
		Description:   "Manage directory synchronization for an existing Adaptive SSO integration.",
		CreateContext: writeSSOSync,
		UpdateContext: writeSSOSync,
		ReadContext:   readSSOSync,
		DeleteContext: deleteSSOSync,
		Importer: &schema.ResourceImporter{StateContext: func(_ context.Context, d *schema.ResourceData, _ any) ([]*schema.ResourceData, error) {
			if err := d.Set("sync_on_apply", true); err != nil {
				return nil, err
			}
			return []*schema.ResourceData{d}, nil
		}},
		CustomizeDiff: func(_ context.Context, d *schema.ResourceDiff, _ any) error {
			config := d.GetRawConfig()
			if config.IsNull() || !config.IsKnown() {
				return nil
			}
			groups := config.GetAttr("groups")
			if !groups.IsKnown() {
				return d.SetNewComputed("groups_managed")
			}
			// Ownership can change without changing the configured set.
			return d.SetNew("groups_managed", !groups.IsNull())
		},
		Schema: map[string]*schema.Schema{
			"provider_id": {
				Type: schema.TypeString, Required: true, ForceNew: true,
				ValidateFunc: validation.StringIsNotWhiteSpace,
				Description:  "ID of the existing SSO integration in this workspace.",
			},
			"login_enabled": {
				Type: schema.TypeBool, Optional: true, Computed: true,
				Description: "Allow sign-in with this provider. Omit to keep the current setting.",
			},
			"auto_sync_enabled": {
				Type: schema.TypeBool, Optional: true, Computed: true,
				Description: "Schedule directory syncs. Independent of one-time syncs.",
			},
			"role_sync_enabled": {
				Type: schema.TypeBool, Optional: true, Computed: true,
				Description: "Sync workspace roles from the identity provider.",
			},
			"groups": {
				Type: schema.TypeSet, Optional: true, Computed: true,
				Elem:        &schema.Schema{Type: schema.TypeString, ValidateFunc: validation.StringIsNotWhiteSpace},
				Description: "Directory group IDs. Omit to leave unmanaged. An empty set clears the selection.",
			},
			"sync_on_apply": {
				Type: schema.TypeBool, Optional: true, Default: true,
				Description: "Run a one-time sync when submitting a nonempty group selection, even if scheduled sync is off.",
			},
			"provider_type":  {Type: schema.TypeString, Computed: true, Description: "Identity provider type."},
			"group_names":    {Type: schema.TypeMap, Computed: true, Elem: &schema.Schema{Type: schema.TypeString}, Description: "Group names keyed by directory ID."},
			"groups_managed": {Type: schema.TypeBool, Computed: true, Description: "Whether Terraform manages the persisted group selection."},
		},
	}
}

func writeSSOSync(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	id := d.Get("provider_id").(string)
	raw := d.GetRawConfig()
	if raw.IsNull() || !raw.IsWhollyKnown() {
		return diag.Errorf("SSO sync settings must be known before applying")
	}
	// Computed state includes server values for omitted settings. Only send
	// configured fields, including explicit false and [].
	flag := func(key string) *bool {
		v := raw.GetAttr(key)
		if v.IsNull() {
			return nil
		}
		b := v.True()
		return &b
	}
	update := adaptive.SSOSyncUpdate{
		LoginEnabled:    flag("login_enabled"),
		AutoSyncEnabled: flag("auto_sync_enabled"),
		RoleSyncEnabled: flag("role_sync_enabled"),
		SyncNow:         d.Get("sync_on_apply").(bool),
	}
	managed := !raw.GetAttr("groups").IsNull()
	// Resending unchanged groups starts a sync by default. Flipping only a
	// login or scheduling flag must not start one.
	requested := !raw.GetAttr("sync_on_apply").IsNull() && d.HasChange("sync_on_apply") && update.SyncNow
	if managed && (d.Id() == "" || d.HasChange("groups") || requested) {
		ids := []string{}
		for _, v := range d.Get("groups").(*schema.Set).List() {
			ids = append(ids, v.(string))
		}
		sort.Strings(ids)
		update.Groups = &ids
	}
	client := meta.(*adaptive.Client)
	var result *adaptive.SSOSync
	var err error
	if update.LoginEnabled == nil && update.AutoSyncEnabled == nil && update.RoleSyncEnabled == nil && update.Groups == nil {
		// A settings POST can create a login method. Never send an empty
		// update merely to start or stop tracking a selection.
		result, err = client.ReadSSOSync(ctx, id)
	} else {
		result, err = client.UpdateSSOSync(ctx, id, update)
	}
	if err != nil {
		return diag.FromErr(err)
	}
	if result == nil {
		return diag.Errorf("SSO integration not found in the workspace")
	}
	if err := d.Set("groups_managed", managed); err != nil {
		return diag.FromErr(err)
	}
	return storeSSOSync(d, result)
}

func readSSOSync(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	result, err := meta.(*adaptive.Client).ReadSSOSync(ctx, d.Id())
	if err != nil {
		return diag.FromErr(err)
	}
	if result == nil {
		d.SetId("")
		return nil
	}
	return storeSSOSync(d, result)
}

func storeSSOSync(d *schema.ResourceData, result *adaptive.SSOSync) diag.Diagnostics {
	ids := make([]string, 0, len(result.Groups))
	names := make(map[string]string, len(result.Groups))
	for _, group := range result.Groups {
		if _, exists := names[group.ID]; exists || group.ID == "" {
			return diag.Errorf("invalid SSO group ID in the server response")
		}
		ids = append(ids, group.ID)
		names[group.ID] = group.Name
	}
	for key, value := range map[string]any{
		"provider_id": result.ProviderID, "provider_type": result.ProviderType,
		"login_enabled": *result.LoginEnabled, "auto_sync_enabled": *result.AutoSyncEnabled,
		"role_sync_enabled": *result.RoleSyncEnabled, "groups": ids, "group_names": names,
	} {
		if err := d.Set(key, value); err != nil {
			return diag.FromErr(err)
		}
	}
	d.SetId(result.ProviderID)
	return nil
}

func deleteSSOSync(ctx context.Context, d *schema.ResourceData, meta any) diag.Diagnostics {
	if d.Get("groups_managed").(bool) {
		if err := meta.(*adaptive.Client).DeleteSSOSync(ctx, d.Id()); err != nil {
			return diag.FromErr(err)
		}
	}
	d.SetId("")
	return nil
}

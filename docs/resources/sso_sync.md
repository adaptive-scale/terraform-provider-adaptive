---
page_title: "adaptive_sso_sync Resource - Adaptive"
description: Manage directory synchronization for an existing Adaptive SSO integration.
---

# adaptive_sso_sync

Use one resource per SSO integration. Supply a workspace administrator service token and an Adaptive server with the Terraform SSO sync API. The server supports Google, Azure Active Directory, JumpCloud and OneLogin.

## Save a Google group selection with sync off

```hcl
resource "adaptive_sso_sync" "google" {
  provider_id       = var.google_integration_id
  groups            = ["engineering-group-id", "operations-group-id"]
  auto_sync_enabled = false
  sync_on_apply     = false
}
```

**Set both switches to false** to pause scheduled syncs and save groups without starting a one-time sync. Setting only `auto_sync_enabled = false` still allows a one-time sync when Terraform submits a nonempty selection. An administrator can still start a manual sync.

## Arguments

- `provider_id` (required string) identifies the existing SSO integration. Changing it replaces the Terraform resource.
- `login_enabled` (optional bool) allows sign-in through the provider.
- `auto_sync_enabled` (optional bool) controls the provider's sync schedule. Scheduling also requires login to be enabled.
- `role_sync_enabled` (optional bool) controls directory role mapping during sync.
- `groups` (optional set of strings) replaces the saved selection with these directory group IDs. Order is ignored. Setting `groups = []` clears the selection. Scheduled syncs can then fall back to previously synced teams.
- `sync_on_apply` (optional bool, default `true`) requests a one-time sync when Terraform creates or changes a nonempty selection. Changing this setting explicitly from false to true also submits the configured groups. Updating only login, schedule or role flags leaves unchanged groups out of the request.

Omitting a login, schedule or role flag leaves its server value unchanged. Omitting `groups` leaves the saved selection unmanaged. To stop managing a selection, remove the argument and apply before destroying the resource.

## State and import

Terraform reads the current flags, group IDs, `provider_type` and `group_names` (a map of group IDs to names). The `groups_managed` output indicates whether Terraform owns the group selection.

```sh
terraform import adaptive_sso_sync.google <integration-id>
```

Import reads the current settings. Apply a configuration with `groups` to take ownership of the selection. Destroy clears the saved selection only when Terraform manages it. The integration, users, teams, login and sync settings remain in Adaptive.

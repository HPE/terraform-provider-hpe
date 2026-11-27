// (C) Copyright 2025 Hewlett Packard Enterprise Development LP

package user

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"

	"github.com/HPE/terraform-provider-hpe/morpheus/configure"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/wodigest"
	"github.com/HPE/terraform-provider-hpe/utils/cleanup"
	"github.com/HPE/terraform-provider-hpe/utils/convert"
	"github.com/HPE/terraform-provider-hpe/utils/schemadefaults"
)

// Ensure provider defined types fully satisfy framework interfaces.
var (
	_ resource.Resource                = &Resource{}
	_ resource.ResourceWithImportState = &Resource{}
	_ resource.ResourceWithModifyPlan  = &Resource{}
)

func NewResource() resource.Resource {
	return &Resource{}
}

// Resource defines the resource implementation.
type Resource struct {
	configure.ResourceWithMorpheusConfigure
	resource.Resource
}

func (r *Resource) Metadata(
	_ context.Context,
	req resource.MetadataRequest,
	resp *resource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_" + "user"
}

func (r *Resource) Schema(
	ctx context.Context,
	_ resource.SchemaRequest,
	resp *resource.SchemaResponse,
) {
	resp.Schema = UserResourceSchema(ctx)
}

// populate user resource model with current API values
func getUserAsState(
	ctx context.Context,
	id int64,
	client *sdk.APIClient,
	priorRoleIds types.Set,
) (UserModel, bool, diag.Diagnostics) {
	var state UserModel
	var diags diag.Diagnostics

	u, hresp, err := client.UsersAPI.GetUser(ctx, id).Execute()
	if errfmt.IsNotFound(hresp) {
		return state, false, diags
	}
	if err != nil || hresp.StatusCode != http.StatusOK {
		diags.AddError(
			"populate user resource",
			fmt.Sprintf("user %d GET failed: ", id)+errfmt.ErrMsg(err, hresp),
		)

		return state, false, diags
	}

	if u.User == nil {
		diags.AddError("API returned nil", "User is nil in the response")

		return state, false, diags
	}

	// role_ids: the API injects auto-assigned roles (e.g. a default role granted
	// by the tenant) that were never in the user's config. Rebuilding the set
	// from the API response would surface those as perpetual drift on a Required
	// attribute. So, like tenant_ids on network_group (PR #1231), carry the
	// configured/prior value forward on a normal refresh and only populate from
	// the API on import (when there is no prior state). MORPH-13857.
	roleIDSet := priorRoleIds
	if priorRoleIds.IsNull() || priorRoleIds.IsUnknown() {
		// Import: no prior state. Skip roles without an Id, since a null element
		// in the set triggers a Terraform correlation error on refresh.
		roleIDValues := []attr.Value{}
		for _, role := range u.User.Roles {
			if role.Id == nil {
				continue
			}
			roleIDValues = append(roleIDValues, convert.Int64ToType(role.Id))
		}

		var d diag.Diagnostics
		roleIDSet, d = types.SetValue(types.Int64Type, roleIDValues)
		diags.Append(d...)
		if diags.HasError() {
			return state, false, diags
		}
	}

	state.Id = convert.Int64ToType(u.User.Id)
	state.TenantId = convert.Int64ToType(u.User.AccountId)
	state.Username = convert.StrToType(u.User.Username)
	state.Email = convert.StrToType(u.User.Email)
	state.FirstName = convert.StrToType(u.User.FirstName)
	state.LastName = convert.StrToType(u.User.LastName)
	state.LinuxUsername = convert.StrToType(u.User.LinuxUsername.Get())
	state.WindowsUsername = convert.StrToType(u.User.WindowsUsername.Get())
	state.LinuxKeyPairId = convert.Int64ToType(u.User.LinuxKeyPairId.Get())
	state.PasswordExpired = convert.BoolToType(u.User.PasswordExpired)
	state.ReceiveNotifications = convert.BoolToType(u.User.ReceiveNotifications)
	state.Enabled = convert.BoolToType(u.User.Enabled)
	state.RoleIds = roleIDSet

	return state, true, diags
}

func (r *Resource) Create(
	ctx context.Context,
	req resource.CreateRequest,
	resp *resource.CreateResponse,
) {
	var plan UserModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var roleIDs []int64
	if !plan.RoleIds.IsNull() && !plan.RoleIds.IsUnknown() {
		diags := plan.RoleIds.ElementsAs(ctx, &roleIDs, false)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	var roles []sdk.AddUserRequestUserRolesInner
	for _, roleID := range roleIDs {
		rolevalue := sdk.AddUserRequestUserRolesInner{
			AddUserRequestUserRolesInnerOneOf: &sdk.AddUserRequestUserRolesInnerOneOf{Id: &roleID},
		}
		roles = append(roles, rolevalue)
	}

	addUser := &sdk.AddUserRequestUser{}

	var config UserModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// required
	username := plan.Username.ValueString()
	addUser.Username = username
	addUser.Email = plan.Email.ValueString()
	addUser.Roles = roles
	addUser.Password = config.PasswordWo.ValueString()

	// require_password_change: create the user with the password marked
	// expired, so the first UI sign-in has to change it (MORPH-18374).
	if plan.RequirePasswordChange.ValueBool() {
		addUser.PasswordExpired = sdk.PtrBool(true)
	}

	// optional
	if !plan.FirstName.IsUnknown() {
		addUser.FirstName = plan.FirstName.ValueStringPointer()
	}
	if !plan.LastName.IsUnknown() {
		addUser.LastName = plan.LastName.ValueStringPointer()
	}
	if !plan.LinuxUsername.IsUnknown() {
		addUser.LinuxUsername = plan.LinuxUsername.ValueStringPointer()
	}
	if !plan.LinuxPasswordWo.IsUnknown() {
		addUser.LinuxPassword = plan.LinuxPasswordWo.ValueStringPointer()
	}
	if !plan.WindowsUsername.IsUnknown() {
		addUser.WindowsUsername = plan.WindowsUsername.ValueStringPointer()
	}
	if !plan.WindowsPasswordWo.IsUnknown() {
		addUser.WindowsPassword = plan.WindowsPasswordWo.ValueStringPointer()
	}
	if !plan.LinuxKeyPairId.IsUnknown() {
		addUser.LinuxKeyPairId.Set(&sdk.AddUserRequestUserLinuxKeyPairId{Int64: plan.LinuxKeyPairId.ValueInt64Pointer()})
	}
	if !plan.ReceiveNotifications.IsUnknown() {
		addUser.ReceiveNotifications = plan.ReceiveNotifications.ValueBoolPointer()
	}
	if !plan.Enabled.IsNull() && !plan.Enabled.IsUnknown() {
		addUser.Enabled = plan.Enabled.ValueBoolPointer()
	}

	client, err := r.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError(
			"create user resource",
			"user "+username+": failed to create client: "+err.Error(),
		)

		return
	}

	apiAddUserReq := client.UsersAPI.AddUser(ctx)
	if !plan.TenantId.IsUnknown() {
		apiAddUserReq = apiAddUserReq.AccountId(plan.TenantId.ValueInt64())
	}

	addUserReq := &sdk.AddUserRequest{User: *addUser}
	user, hresp, err := apiAddUserReq.AddUserRequest(*addUserReq).Execute()

	if err != nil || hresp.StatusCode != http.StatusOK {
		resp.Diagnostics.AddError(
			"create user resource",
			"user "+username+" POST failed: "+errfmt.ErrMsg(err, hresp),
		)

		return
	}

	if user.User == nil {
		resp.Diagnostics.AddError("API returned nil", "User is nil in the response")

		return
	}

	if user.User.Id == nil {
		resp.Diagnostics.AddError(
			"create user resource",
			"user "+username+": id is nil",
		)

		return
	}

	id := *user.User.Id
	plan.Id = types.Int64Value(id)

	// Helper to taint the resource state on an error after the POST request
	taintResourceState := func(id int64) {
		cleanup.TaintResourceState(ctx, cleanup.TaintResourceStateConfig{
			ResourceType: "user",
			ResourceID:   id,
			StateWriter:  &resp.State,
			Diagnostics:  &resp.Diagnostics,
		})
	}

	state, found, pdiags := getUserAsState(ctx, id, client, plan.RoleIds)
	if !found && !pdiags.HasError() {
		pdiags.AddError("create user resource", fmt.Sprintf("user %d was created but could not be read", id))
	}
	if pdiags.HasError() {
		resp.Diagnostics.Append(pdiags...)
		resp.Diagnostics.AddError(
			"create user resource",
			fmt.Sprintf("user %d: failed to read from api", id),
		)
		taintResourceState(id)

		return
	}

	// special case - can't read from API
	state.PasswordWoVersion = plan.PasswordWoVersion
	state.WindowsPasswordWoVersion = plan.WindowsPasswordWoVersion
	state.LinuxPasswordWoVersion = plan.LinuxPasswordWoVersion
	state.RequirePasswordChange = plan.RequirePasswordChange // not in the API
	state.WriteOnlyRevision = wodigest.NewRevision()
	resp.Diagnostics.Append(wo.Store(ctx, resp.Private, req.Config)...)

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		resp.Diagnostics.AddError(
			"failed to set user state",
			fmt.Sprintf("User %d was created but state could not be saved", id),
		)
		taintResourceState(id)

		return
	}
}

// Note that the following are not updateable via the API:
// LinuxUsername
// WindowsUsername
// LinuxKeyPairId
// TenantId
func (r *Resource) Update(
	ctx context.Context,
	req resource.UpdateRequest,
	resp *resource.UpdateResponse,
) {
	var plan, state, config UserModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var roleIDs []int64
	if !plan.RoleIds.IsNull() && !plan.RoleIds.IsUnknown() {
		diags := plan.RoleIds.ElementsAs(ctx, &roleIDs, false)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	var roles []sdk.UpdateUserRequestUserRolesInner
	for _, roleID := range roleIDs {
		rolevalue := sdk.UpdateUserRequestUserRolesInner{
			UpdateUserRequestUserRolesInnerOneOf: &sdk.UpdateUserRequestUserRolesInnerOneOf{Id: roleID},
		}
		roles = append(roles, rolevalue)
	}

	updateUser := &sdk.UpdateUserRequestUser{}

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	username := plan.Username.ValueString()

	// non-nullable
	updateUser.Username = sdk.PtrString(username)
	updateUser.Email = plan.Email.ValueStringPointer()
	updateUser.Roles = roles

	// ModifyPlan marks write_only_revision unknown when a write-only value
	// changed (or a deprecated *_wo_version marker did); that is the signal
	// to re-send the configured write-only values. See write_only.go.
	resend := plan.WriteOnlyRevision.IsUnknown()

	passwordSent := false

	if resend && !config.PasswordWo.IsNull() && !config.PasswordWo.IsUnknown() {
		updateUser.Password = config.PasswordWo.ValueStringPointer()
		passwordSent = true
	}

	// require_password_change marks the password expired in two cases: a new
	// password set by the administrator while the flag is on is a temporary
	// one again, and turning the flag on for an existing user expires their
	// current password. Nothing is sent otherwise -- not for false, not for
	// true staying true -- so the user's own change, which clears the flag,
	// stays cleared (MORPH-18374).
	turnedOn := plan.RequirePasswordChange.ValueBool() && !state.RequirePasswordChange.ValueBool()
	if plan.RequirePasswordChange.ValueBool() && (passwordSent || turnedOn) {
		updateUser.PasswordExpired = sdk.PtrBool(true)
	}

	// nullable
	if plan.FirstName.IsNull() {
		updateUser.FirstName.Set(nil)
	} else {
		updateUser.FirstName.Set(plan.FirstName.ValueStringPointer())
	}

	if plan.LastName.IsNull() {
		updateUser.LastName.Set(nil)
	} else {
		updateUser.LastName.Set(plan.LastName.ValueStringPointer())
	}

	if plan.LinuxKeyPairId.IsUnknown() || plan.LinuxKeyPairId.IsNull() {
		updateUser.LinuxKeyPairId.Set(nil)
	} else {
		updateUser.LinuxKeyPairId.Set(&sdk.UpdateUserRequestUserLinuxKeyPairId{Int64: plan.LinuxKeyPairId.ValueInt64Pointer()})
	}

	// A username removed from the configuration is planned as null (see
	// NullableStringUpdateModifier). It is sent as "" rather than as an
	// explicit null: the API validates these two fields on key presence with a
	// validator that is not null-safe and answers a null with HTTP 500
	// (MORPH-18060; Windows on 9.0.1 and 9.1.0, Linux on 9.0.1), whereas ""
	// clears the field and reads back as null, so state converges. MORPH-18061.
	updateUser.LinuxUsername.Set(sdk.PtrString(plan.LinuxUsername.ValueString()))
	updateUser.WindowsUsername.Set(sdk.PtrString(plan.WindowsUsername.ValueString()))

	updateUser.ReceiveNotifications = plan.ReceiveNotifications.ValueBoolPointer()
	// Sent only when known: enabled has no default, so a configuration that
	// does not set it plans the current value (or unknown), and an unknown
	// must not go out as false.
	if !plan.Enabled.IsNull() && !plan.Enabled.IsUnknown() {
		updateUser.Enabled = plan.Enabled.ValueBoolPointer()
	}

	if resend && !config.LinuxPasswordWo.IsNull() && !config.LinuxPasswordWo.IsUnknown() {
		updateUser.LinuxPassword.Set(config.LinuxPasswordWo.ValueStringPointer())
	}

	if resend && !config.WindowsPasswordWo.IsNull() && !config.WindowsPasswordWo.IsUnknown() {
		updateUser.WindowsPassword.Set(config.WindowsPasswordWo.ValueStringPointer())
	}

	client, err := r.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError(
			"update user resource",
			"user "+username+": failed to create client: "+err.Error(),
		)

		return
	}

	id := plan.Id.ValueInt64()

	// Disabling the user the provider signs in as would delete its own access
	// token: the update would succeed, the read-back after it would be refused,
	// and no later run could authenticate. Refuse it instead.
	if disablesUser(plan, state) {
		resp.Diagnostics.Append(refuseDisablingSelf(ctx, client, id, username)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	apiUpdateUserReq := client.UsersAPI.UpdateUser(ctx, id)

	updateUserReq := &sdk.UpdateUserRequest{User: *updateUser}
	user, hresp, err := apiUpdateUserReq.UpdateUserRequest(*updateUserReq).Execute()

	if err != nil || hresp.StatusCode != http.StatusOK {
		// Until MORPH-18061 a 500 here was assumed to be a transient API fault
		// and the update judged by re-reading the user's lastUpdated; the 500
		// was in fact the API rejecting the request (MORPH-18060), so the
		// heuristic only hid the real error as "resource was not updated".
		// A failed PUT is now reported as what it is.
		resp.Diagnostics.AddError(
			"update user resource",
			"user "+username+" PUT failed: "+errfmt.ErrMsg(err, hresp),
		)

		return
	}

	if user.User == nil || user.User.Id == nil {
		resp.Diagnostics.AddError(
			"update user resource",
			"user "+username+": id is nil",
		)

		return
	}

	newid := *user.User.Id
	if newid != id {
		resp.Diagnostics.AddError(
			"update user resource",
			"user "+username+": id mismatch "+fmt.Sprintf("%d != %d", id, newid),
		)

		return
	}

	prior := state

	state, found, pdiags := getUserAsState(ctx, newid, client, plan.RoleIds)
	if !found && !pdiags.HasError() {
		pdiags.AddError("update user resource", fmt.Sprintf("user %d not found after update", id))
	}
	if pdiags.HasError() {
		resp.Diagnostics.Append(pdiags...)
		resp.Diagnostics.AddError(
			"update user resource",
			fmt.Sprintf("user %d: failed to read from api", id),
		)

		return
	}

	// special cases - can't read from API
	state.PasswordWoVersion = plan.PasswordWoVersion
	state.WindowsPasswordWoVersion = plan.WindowsPasswordWoVersion
	state.LinuxPasswordWoVersion = plan.LinuxPasswordWoVersion
	state.RequirePasswordChange = plan.RequirePasswordChange // not in the API

	state.WriteOnlyRevision = prior.WriteOnlyRevision
	if resend {
		state.WriteOnlyRevision = wodigest.NewRevision()
	}

	// Always record the digests of the configured values, sent or not, so an
	// import sentinel or a missing digest never survives an update.
	resp.Diagnostics.Append(wo.Store(ctx, resp.Private, req.Config)...)

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *Resource) Read(
	ctx context.Context,
	req resource.ReadRequest,
	resp *resource.ReadResponse,
) {
	var plan UserModel

	diags := req.State.Get(ctx, &plan)
	if diags.HasError() {
		return
	}

	client, err := r.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError(
			"read user resource",
			"new client call failed with "+err.Error(),
		)

		return
	}

	id := plan.Id.ValueInt64()
	state, found, pdiags := getUserAsState(ctx, id, client, plan.RoleIds)
	if pdiags.HasError() {
		resp.Diagnostics.Append(pdiags...)
		resp.Diagnostics.AddError(
			"read user resource",
			fmt.Sprintf("user %d: failed to read from api", id),
		)

		return
	}

	// The user was deleted out of band (Morpheus returned 404); remove it
	// from state so the next plan recreates it instead of erroring.
	if !found {
		tflog.Info(ctx, fmt.Sprintf("user %d not found, removing from state", id))
		resp.State.RemoveResource(ctx)

		return
	}

	// special cases - can't read from API
	state.PasswordWoVersion = plan.PasswordWoVersion
	state.WindowsPasswordWoVersion = plan.WindowsPasswordWoVersion
	state.LinuxPasswordWoVersion = plan.LinuxPasswordWoVersion
	state.RequirePasswordChange = plan.RequirePasswordChange // not in the API
	state.WriteOnlyRevision = plan.WriteOnlyRevision         // not in the API; carried from prior state

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Fill any schema-declared default the API omitted (null in state) so an
	// imported resource does not plan a change nobody made. MORPH-16192.
	resp.Diagnostics.Append(
		schemadefaults.Apply(ctx, UserResourceSchema(ctx), &resp.State)...,
	)
}

func (r *Resource) Delete(
	ctx context.Context,
	req resource.DeleteRequest,
	resp *resource.DeleteResponse,
) {
	var data UserModel

	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)

	if resp.Diagnostics.HasError() {
		return
	}

	id := data.Id.ValueInt64()
	client, _ := r.NewClient(ctx)
	result, hresp, err := client.UsersAPI.DeleteUser(ctx, id).Execute()
	if err := errfmt.CheckDeleted(result, err, hresp); err != nil {
		resp.Diagnostics.AddError(
			"delete user resource",
			fmt.Sprintf("user %d: DELETE failed ", id)+err.Error(),
		)

		return
	}
}

func (r *Resource) ImportState(
	ctx context.Context,
	req resource.ImportStateRequest,
	resp *resource.ImportStateResponse,
) {
	// The import ID is the user id, optionally followed by the sha256 digests
	// of the configured write-only values: "<id>#password_wo=<hex>[&...]".
	rawID, ok := wo.Import(ctx, req, resp)
	if !ok {
		return
	}

	id, err := strconv.Atoi(rawID)
	if err != nil {
		resp.Diagnostics.AddError(
			"import user resource",
			"provided import ID '"+rawID+"' is invalid (non-number)",
		)

		return
	}

	diags := resp.State.SetAttribute(
		ctx, path.Root("id"), id,
	)
	resp.Diagnostics.Append(diags...)
}

// disablesUser reports whether an update turns a user off: enabled is planned
// false and is not already false.
func disablesUser(plan, state UserModel) bool {
	if plan.Enabled.IsNull() || plan.Enabled.IsUnknown() || plan.Enabled.ValueBool() {
		return false
	}

	return state.Enabled.IsNull() || state.Enabled.IsUnknown() || state.Enabled.ValueBool()
}

// refuseDisablingSelf returns an error when the user being disabled is the one
// the provider is signed in as. Morpheus deletes a disabled user's access
// tokens and ends its sessions, so the provider would lock itself out halfway
// through the apply. When the signed-in user cannot be determined the update
// goes ahead with a warning rather than being blocked.
func refuseDisablingSelf(ctx context.Context, client *sdk.APIClient, id int64, username string) diag.Diagnostics {
	var diags diag.Diagnostics

	who, hresp, err := client.AuthenticationAPI.Whoami(ctx).Execute()
	if err := errfmt.CheckResponse(err, hresp); err != nil || who == nil || who.User == nil || who.User.Id == nil {
		detail := "the response did not identify the signed-in user"
		if err != nil {
			detail = err.Error()
		}

		diags.AddAttributeWarning(path.Root("enabled"), "Could not check which user the provider is signed in as",
			"user "+username+" is being disabled, and the provider could not confirm that it is not the user it "+
				"signs in as ("+detail+"). If it is, Morpheus deletes its access token and this and later runs fail "+
				"to authenticate.")

		return diags
	}

	if *who.User.Id == id {
		diags.AddAttributeError(path.Root("enabled"), "Refusing to disable the provider's own user",
			fmt.Sprintf("user %s (id %d) is the user the provider is signed in as. Morpheus deletes a disabled "+
				"user's access tokens and ends its sessions, so the provider would lose access partway through the "+
				"apply and no later run could sign in. Disable it with another user's credentials, or leave "+
				"enabled unset.", username, id))
	}

	return diags
}

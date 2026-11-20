// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

// externalProvisionTypeCode is the provision type of the cluster layouts that
// register an existing Kubernetes cluster rather than provisioning one.
const externalProvisionTypeCode = "external"

// Write-only attribute paths of the config_external_kubernetes block.
const (
	externalKubernetesTokenAttr  = "config_external_kubernetes.api_token_wo"      //nolint:gosec // an attribute name, not a credential
	externalKubernetesAccessAttr = "config_external_kubernetes.service_access_wo" //nolint:gosec // an attribute name, not a credential
)

// externalKubernetesConfig builds the server.config map Morpheus expects when
// registering an external Kubernetes cluster: apiUrl from the plan, and the
// write-only apiToken / serviceAccess from the configuration (write-only values
// never reach the plan). Unset credentials are omitted rather than sent empty.
func externalKubernetesConfig(plan, config ConfigExternalKubernetesValue) map[string]any {
	cfg := map[string]any{}

	if !plan.ApiUrl.IsNull() && !plan.ApiUrl.IsUnknown() {
		cfg["apiUrl"] = plan.ApiUrl.ValueString()
	}

	if !config.ApiTokenWo.IsNull() && !config.ApiTokenWo.IsUnknown() {
		cfg["apiToken"] = config.ApiTokenWo.ValueString()
	}

	if !config.ServiceAccessWo.IsNull() && !config.ServiceAccessWo.IsUnknown() {
		cfg["serviceAccess"] = config.ServiceAccessWo.ValueString()
	}

	return cfg
}

// externalKubernetesDeleteParams reports the query parameters the cluster
// DELETE needs for the given cluster type code. Every cluster is force-deleted
// so that one stuck in provisioning can still be removed. An external
// Kubernetes cluster is only a registration: Morpheus did not create the
// cluster, so removeResources=off tells it to drop the record and leave the
// cluster running rather than try to tear down resources it does not own.
func externalKubernetesDeleteParams(clusterTypeCode string) (force string, removeResources string, set bool) {
	if clusterTypeCode == clusterTypeCodeExternalKubernetes {
		return "on", "off", true
	}

	return "on", "", false
}

// applyDeleteParams applies externalKubernetesDeleteParams to a DELETE request.
func applyDeleteParams(req sdk.ApiDeleteClusterRequest, state ClusterModel) sdk.ApiDeleteClusterRequest {
	clusterTypeCode := state.ClusterTypeCode.ValueString()
	if isExternalKubernetes(state) {
		clusterTypeCode = clusterTypeCodeExternalKubernetes
	}
	force, removeResources, set := externalKubernetesDeleteParams(clusterTypeCode)

	req = req.Force(force)
	if set {
		req = req.RemoveResources(removeResources)
	}

	return req
}

// requireExternalLayout refuses the operation when config_external_kubernetes
// is set but the selected cluster layout is not of provision type "external":
// Morpheus would try to provision hosts for the layout and the registration
// credentials would be ignored. Only a missing endpoint or provision type is
// tolerated for compatibility; other lookup failures must not bypass the gate.
func requireExternalLayout(
	ctx context.Context,
	client *sdk.APIClient,
	layoutId int64,
) diag.Diagnostics {
	var diags diag.Diagnostics

	resp, httpResp, err := client.ClusterLayoutsAPI.GetClusterLayout(ctx, layoutId).Execute()
	if httpResp != nil && httpResp.StatusCode == http.StatusNotFound {
		tflog.Warn(ctx, "skipping external Kubernetes layout gate: layout endpoint returned 404",
			map[string]any{"layout_id": layoutId})

		return diags
	}
	if err != nil || httpResp == nil || httpResp.StatusCode != http.StatusOK || resp == nil || resp.Layout == nil {
		diags.AddAttributeError(path.Root("layout_id"), "Could not validate external Kubernetes layout",
			fmt.Sprintf("Cluster layout %d could not be read. Check connectivity, permissions and appliance health before retrying.", layoutId))

		return diags
	}

	var code *string
	if resp.Layout.ProvisionType != nil {
		code = resp.Layout.ProvisionType.Code
	}

	if refuse, detail := decideExternalLayout(ctx, layoutId, code); refuse {
		diags.AddAttributeError(
			path.Root("config_external_kubernetes"),
			"External Kubernetes registration requires a layout of provision type \"external\"",
			detail,
		)
	}

	return diags
}

// decideExternalLayout is the pure half of requireExternalLayout. It refuses
// only when the layout's provision type is known and is not "external"; an
// unknown provision type fails open.
func decideExternalLayout(ctx context.Context, layoutId int64, provisionTypeCode *string) (refuse bool, detail string) {
	if provisionTypeCode == nil || *provisionTypeCode == "" {
		tflog.Warn(ctx, "skipping external Kubernetes layout gate: layout has no provisionType", map[string]any{
			"layout_id": layoutId,
		})

		return false, ""
	}

	if *provisionTypeCode == externalProvisionTypeCode {
		return false, ""
	}

	return true, fmt.Sprintf(
		"config_external_kubernetes registers an existing Kubernetes cluster, which needs a "+
			"cluster layout of provision type %q (for example the \"External Kubernetes\" layout). "+
			"Layout %d has provision type %q. Select an external layout, or use config / "+
			"config_hvm to provision a cluster with this layout.",
		externalProvisionTypeCode, layoutId, *provisionTypeCode,
	)
}

// externalKubernetesDigest carries the appliance-side view of an external
// Kubernetes cluster's credentials: the cluster GET echoes config.apiToken and
// config.serviceAccess back (MORPH-19991 tracks the leak), so their digest is
// the drift baseline. Each field is present only when explicitly returned.
type externalKubernetesDigest struct {
	token         string
	access        string
	tokenPresent  bool
	accessPresent bool
}

// newExternalKubernetesDigest reads the credentials out of a cluster GET's
// config map. Omitted fields teach nothing; an explicit empty string can
// indicate that a credential has been cleared.
func newExternalKubernetesDigest(config map[string]any) *externalKubernetesDigest {
	if config == nil {
		return &externalKubernetesDigest{}
	}

	token, hasToken := config["apiToken"].(string)
	access, hasAccess := config["serviceAccess"].(string)

	if !hasToken && !hasAccess {
		return &externalKubernetesDigest{}
	}

	return &externalKubernetesDigest{
		token:         sha256Hex(token),
		access:        sha256Hex(access),
		tokenPresent:  hasToken,
		accessPresent: hasAccess,
	}
}

// sha256Hex is the hex-encoded sha256 of s; "" for an empty s so a credential
// the appliance does not hold compares as "no secret" rather than as a hash.
func sha256Hex(s string) string {
	if s == "" {
		return ""
	}

	sum := sha256.Sum256([]byte(s))

	return hex.EncodeToString(sum[:])
}

// externalKubernetesTokenExtractor is the wodigest.HashExtractor for
// config_external_kubernetes.api_token_wo.
func externalKubernetesTokenExtractor(resp any) (string, bool) {
	d, ok := resp.(*externalKubernetesDigest)
	if !ok || d == nil || !d.tokenPresent {
		return "", false
	}

	return d.token, true
}

// externalKubernetesAccessExtractor is the wodigest.HashExtractor for
// config_external_kubernetes.service_access_wo.
func externalKubernetesAccessExtractor(resp any) (string, bool) {
	d, ok := resp.(*externalKubernetesDigest)
	if !ok || d == nil || !d.accessPresent {
		return "", false
	}

	return d.access, true
}

// isExternalKubernetes reports whether the state describes an external
// Kubernetes registration (the typed block is set, or the cluster type code
// says so on a generic-config cluster).
func isExternalKubernetes(state ClusterModel) bool {
	if hasExternalKubernetesConfig(state) {
		return true
	}

	return state.ClusterTypeCode.ValueString() == clusterTypeCodeExternalKubernetes
}

func hasExternalKubernetesConfig(state ClusterModel) bool {
	return !state.ConfigExternalKubernetes.IsNull() && !state.ConfigExternalKubernetes.IsUnknown()
}

// driftDigest picks credential digests only for typed external registrations;
// generic configurations retain their per-host SSH password baseline.
func driftDigest(ctx context.Context, client *sdk.APIClient, clusterID int64, state ClusterModel, read clusterRead) any {
	if hasExternalKubernetesConfig(state) {
		return newExternalKubernetesDigest(read.apiConfig)
	}

	return clusterHostHashes(ctx, client, clusterID)
}

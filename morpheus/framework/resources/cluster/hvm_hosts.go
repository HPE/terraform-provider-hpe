// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

// HVM 2.0 clusters are built on existing machines, listed in
// server.ssh_hosts. This file makes that set the membership Terraform manages
// in place, as config_hks.manual.worker_hosts is for HKS workers: a host
// added to the set is added to the cluster through the cluster's Add Worker
// API, a host removed from the set is removed from the cluster through the
// server API (the cluster endpoint does not remove HVM members), and the
// appliance's view of the membership is read back on refresh.
//
// The semantics are the HKS ones: a host that disappears from the cluster is
// re-added; a host the appliance has that is not configured is left alone,
// listed in the computed server.ssh_hosts_all and named by a warning, unless
// remove_unmanaged_nodes is set, in which case a refresh records it in
// ssh_hosts so the plan shows its removal. Only a refresh may record the
// appliance's membership over the configured set.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v5"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/sdkfuncs"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/wodigest"
)

const hvmHostOperation = "update HVM cluster hosts"

// The host waits are variables so tests can shorten them.
var (
	// hvmHostPollInterval is how often the cluster's hosts are re-read while
	// an added or removed host is awaited.
	hvmHostPollInterval = 10 * time.Second
	// hvmHostAddTimeout bounds the wait for an added host: converting an
	// existing machine into a hypervisor installs and configures it.
	hvmHostAddTimeout = 45 * time.Minute
	// hvmHostRemoveTimeout bounds the wait for a removed host's record to go.
	hvmHostRemoveTimeout = 15 * time.Minute
	// hvmHostListMax is the requested page size; inventories always walk all
	// returned pages, including when the appliance caps them below this size.
	hvmHostListMax = int64(500)
)

var (
	hvmSSHHostsPath = path.Root("server").AtName("ssh_hosts")

	// errHVMHostStillPresent is returned by waitForHVMHost when a removed host
	// is still in the cluster once the wait is over.
	errHVMHostStillPresent = errors.New("host still present")
)

// usesHVMHosts reports whether the cluster is an HVM cluster whose hosts are
// configured: config_hvm is set and server.ssh_hosts is known and non-null.
func usesHVMHosts(plan ClusterModel) bool {
	if plan.ConfigHvm.IsNull() || plan.ConfigHvm.IsUnknown() {
		return false
	}
	if plan.Server.IsNull() || plan.Server.IsUnknown() {
		return false
	}

	return !plan.Server.SshHosts.IsNull() && !plan.Server.SshHosts.IsUnknown()
}

// discardsHVMHosts reports whether the plan drops server.ssh_hosts from a
// cluster whose hosts are managed through it while keeping config_hvm: an
// empty membership, which would be read as removing every host. Dropping
// config_hvm itself is not a discard -- the hosts then simply stop being
// managed in place.
func discardsHVMHosts(prior, plan ClusterModel) bool {
	return usesHVMHosts(prior) && !plan.ConfigHvm.IsNull() && !plan.ConfigHvm.IsUnknown() &&
		!plan.Server.IsNull() && !plan.Server.IsUnknown() && plan.Server.SshHosts.IsNull()
}

// ---------------------------------------------------------------------------
// Plan
// ---------------------------------------------------------------------------

// serverRequiresReplace replaces the cluster on any server change except
// ssh_hosts, whose own plan modifier decides (in place on an HVM cluster),
// and the computed ssh_hosts_all.
func serverRequiresReplace() planmodifier.Object {
	description := "Any change to server other than ssh_hosts replaces the cluster."

	return objectplanmodifier.RequiresReplaceIf(
		func(ctx context.Context, req planmodifier.ObjectRequest, resp *objectplanmodifier.RequiresReplaceIfFuncResponse) {
			if req.StateValue.IsNull() || req.PlanValue.IsUnknown() {
				resp.RequiresReplace = !req.StateValue.Equal(req.PlanValue)

				return
			}

			resp.RequiresReplace = !withoutServerHosts(ctx, req.StateValue).Equal(withoutServerHosts(ctx, req.PlanValue))
		},
		description,
		description,
	)
}

// lvmEnabledRequiresReplace is the plan modifier of server.lvm_enabled: a
// change replaces the cluster, as any server change does, except between
// unset and false, which are the same setting -- the API reads "on" only.
// A state recorded before the attribute had a default, or by an import,
// holds null; against a configuration that omits it or says false, that is
// an in-place update of the record, not a replacement.
func lvmEnabledRequiresReplace() planmodifier.Bool {
	description := "A change other than between unset and false replaces the cluster."

	return boolplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.BoolRequest, resp *boolplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = lvmEnabled(req.StateValue) != lvmEnabled(req.PlanValue)
		},
		description,
		description,
	)
}

// lvmEnabled is the setting a server.lvm_enabled value stands for: on only
// when it is true.
func lvmEnabled(value types.Bool) bool {
	return !value.IsNull() && !value.IsUnknown() && value.ValueBool()
}

// withoutServerHosts clears server.ssh_hosts and server.ssh_hosts_all so the
// remaining settings can be compared on their own, and writes lvm_enabled as
// the setting it stands for (see lvmEnabledRequiresReplace).
func withoutServerHosts(ctx context.Context, value types.Object) attr.Value {
	if value.IsNull() || value.IsUnknown() {
		return value
	}

	attributes := value.Attributes()
	attributes["ssh_hosts"] = types.SetNull(SshHostsValue{}.Type(ctx))
	attributes["ssh_hosts_all"] = types.SetNull(SshHostsAllValue{}.Type(ctx))
	if lvm, ok := attributes["lvm_enabled"].(types.Bool); ok && !lvm.IsUnknown() {
		attributes["lvm_enabled"] = types.BoolValue(lvmEnabled(lvm))
	}

	result, diags := types.ObjectValue(value.AttributeTypes(ctx), attributes)
	if diags.HasError() {
		return value
	}

	return result
}

// hvmHostsAllPlan is the plan modifier of server.ssh_hosts_all. A computed
// attribute is unknown in the plan of any update, which reads as every host
// being removed and replaced; the value is predictable instead. A change to
// ssh_hosts removes, adds and renames the same hosts here (by address; an
// added host with its address in canonical form and its configured name,
// which is how the read records a host in ssh_hosts, whichever of the host's
// addresses the appliance reports first); any other update keeps the
// recorded list. A recorded list that does not carry a removed or renamed
// host under its configured address cannot be planned from, and the list is
// left unknown. A host that joins or leaves outside Terraform between the
// refresh and the apply shows afterwards, as drift.
func hvmHostsAllPlan() planmodifier.Set {
	return hvmHostsAllModifier{}
}

type hvmHostsAllModifier struct{}

func (hvmHostsAllModifier) Description(_ context.Context) string {
	return "Planned from the change to ssh_hosts: the hosts it removes, adds and renames are removed, added and " +
		"renamed here; any other update keeps the recorded list. A host added under an address other than the one " +
		"it is already listed under appears under both until the next refresh."
}

func (m hvmHostsAllModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (hvmHostsAllModifier) PlanModifySet(ctx context.Context, req planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	// Creating or destroying, already known, or never read: nothing to plan from.
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || !req.PlanValue.IsUnknown() || req.StateValue.IsNull() {
		return
	}
	// Without config_hvm the hosts are no longer managed in place, and the
	// read records no ssh_hosts_all.
	var configHvm ConfigHvmValue
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("config_hvm"), &configHvm)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if configHvm.IsNull() {
		resp.PlanValue = types.SetNull(SshHostsAllValue{}.Type(ctx))

		return
	}
	hostsPath := req.Path.ParentPath().AtName("ssh_hosts")
	var prior, planned types.Set
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, hostsPath, &prior)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, hostsPath, &planned)...)
	if resp.Diagnostics.HasError() || planned.IsUnknown() {
		return
	}
	value, diags := plannedHVMHostsAll(ctx, req.StateValue, prior, planned)
	resp.Diagnostics.Append(diags...)
	if !diags.HasError() {
		resp.PlanValue = value
	}
}

// plannedHVMHostsAll applies the change from prior to planned ssh_hosts to
// all, the recorded ssh_hosts_all. An entry whose address is not known yet
// leaves the list unknown.
func plannedHVMHostsAll(ctx context.Context, all, prior, planned types.Set) (types.Set, diag.Diagnostics) {
	priorEntries, diags := decodeSSHHosts(ctx, prior)
	plannedEntries, plannedDiags := decodeSSHHosts(ctx, planned)
	diags.Append(plannedDiags...)
	if diags.HasError() {
		return all, diags
	}
	for _, entry := range plannedEntries {
		if entry.unknown {
			return types.SetUnknown(SshHostsAllValue{}.Type(ctx)), diags
		}
	}
	priorHosts, plannedHosts := sshHostsByAddress(priorEntries), sshHostsByAddress(plannedEntries)

	recordedAddresses := make(map[netip.Addr]bool, len(all.Elements()))
	for _, element := range all.Elements() {
		if host, ok := element.(SshHostsAllValue); ok {
			if address, valid := parseHostAddress(host.Ip.ValueString()); valid {
				recordedAddresses[address] = true
			}
		}
	}
	unknown := types.SetUnknown(SshHostsAllValue{}.Type(ctx))

	// Removed, added and renamed hosts are replaced by what the plan says.
	changed := make(map[netip.Addr]bool)
	var replaced []sshHostEntry
	for address := range priorHosts {
		if _, keep := plannedHosts[address]; !keep {
			if !recordedAddresses[address] {
				return unknown, diags
			}
			changed[address] = true
		}
	}
	for address, entry := range plannedHosts {
		if before, had := priorHosts[address]; !had || before.name != entry.name {
			if had && !recordedAddresses[address] {
				return unknown, diags
			}
			changed[address] = true
			replaced = append(replaced, entry)
		}
	}
	sort.Slice(replaced, func(i, j int) bool { return replaced[i].address.Less(replaced[j].address) })

	elements := make([]attr.Value, 0, len(all.Elements())+len(replaced))
	for _, element := range all.Elements() {
		host, ok := element.(SshHostsAllValue)
		if !ok {
			return all, diags
		}
		if address, valid := parseHostAddress(host.Ip.ValueString()); !valid || !changed[address] {
			elements = append(elements, element)
		}
	}
	for _, entry := range replaced {
		value, valueDiags := NewSshHostsAllValue(SshHostsAllValue{}.AttributeTypes(ctx), map[string]attr.Value{
			"ip":   types.StringValue(entry.address.String()),
			"name": types.StringValue(entry.name),
		})
		diags.Append(valueDiags...)
		if diags.HasError() {
			return all, diags
		}
		elements = append(elements, value)
	}
	result, setDiags := types.SetValue(SshHostsAllValue{}.Type(ctx), elements)
	diags.Append(setDiags...)

	return result, diags
}

// hvmHostsRequiresReplace is the plan modifier of server.ssh_hosts: a change
// to the set replaces the cluster, as it always did, unless the cluster is an
// HVM cluster, whose hosts are added and removed in place.
func hvmHostsRequiresReplace() planmodifier.Set {
	return hvmHostsReplaceModifier{}
}

type hvmHostsReplaceModifier struct{}

func (hvmHostsReplaceModifier) Description(_ context.Context) string {
	return "A change replaces the cluster unless it is an HVM cluster, whose hosts change in place."
}

func (m hvmHostsReplaceModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (hvmHostsReplaceModifier) PlanModifySet(
	ctx context.Context,
	req planmodifier.SetRequest,
	resp *planmodifier.SetResponse,
) {
	// Creating, or being destroyed: nothing to compare.
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	if req.PlanValue.IsUnknown() || req.PlanValue.Equal(req.StateValue) {
		return
	}

	var configHvm ConfigHvmValue

	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("config_hvm"), &configHvm)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !configHvm.IsNull() && !configHvm.IsUnknown() {
		// An HVM cluster: the hosts are reconciled in place by Update.
		return
	}

	resp.RequiresReplace = true
}

// validateHVMHosts checks server.ssh_hosts of an HVM cluster: at least one
// host, each with a valid, distinct address.
func validateHVMHosts(ctx context.Context, model ClusterModel) diag.Diagnostics {
	var diags diag.Diagnostics

	if !usesHVMHosts(model) {
		return diags
	}

	entries, entryDiags := decodeSSHHosts(ctx, model.Server.SshHosts)
	diags.Append(entryDiags...)
	if diags.HasError() {
		return diags
	}
	if len(model.Server.SshHosts.Elements()) == 0 {
		diags.AddAttributeError(hvmSSHHostsPath, "No hosts",
			"An HVM cluster needs at least one host in server.ssh_hosts.")
	}

	seen := make(map[netip.Addr]string)
	for _, entry := range entries {
		if entry.unknown {
			continue
		}
		if !entry.valid {
			diags.AddAttributeError(hvmSSHHostsPath, "Invalid network address",
				fmt.Sprintf("%q is not an IP address.", entry.spelling))

			continue
		}
		if other, dup := seen[entry.address]; dup {
			diags.AddAttributeError(hvmSSHHostsPath, "Duplicate host address",
				fmt.Sprintf("%q and %q are the same host.", other, entry.spelling))

			continue
		}
		if strings.TrimSpace(entry.name) == "" {
			diags.AddAttributeError(hvmSSHHostsPath, "Missing host name", "Each managed HVM host needs a nonempty name.")
		}
		seen[entry.address] = entry.spelling
	}

	return diags
}

// ---------------------------------------------------------------------------
// Configured hosts
// ---------------------------------------------------------------------------

// sshHostEntry is one server.ssh_hosts element.
type sshHostEntry struct {
	address  netip.Addr
	spelling string // the address as configured
	name     string
	valid    bool // spelling parses as an address
	unknown  bool // the address is not known yet
}

// decodeSSHHosts reads the elements of server.ssh_hosts.
func decodeSSHHosts(ctx context.Context, set types.Set) ([]sshHostEntry, diag.Diagnostics) {
	var diags diag.Diagnostics

	if set.IsNull() || set.IsUnknown() {
		return nil, diags
	}

	entries := make([]sshHostEntry, 0, len(set.Elements()))
	for _, element := range set.Elements() {
		if element.IsUnknown() {
			entries = append(entries, sshHostEntry{unknown: true})

			continue
		}
		var value SshHostsValue

		switch typed := element.(type) {
		case SshHostsValue:
			value = typed
		case basetypes.ObjectValue:
			converted, convDiags := NewSshHostsValue(typed.AttributeTypes(ctx), typed.Attributes())
			diags.Append(convDiags...)
			if diags.HasError() {
				return nil, diags
			}
			value = converted
		default:
			diags.AddAttributeError(hvmSSHHostsPath, "Unexpected host element",
				fmt.Sprintf("Element of type %T.", element))

			return nil, diags
		}

		entry := sshHostEntry{name: value.Name.ValueString()}
		if value.Ip.IsUnknown() || value.Name.IsUnknown() {
			entry.unknown = true
		} else {
			entry.spelling = value.Ip.ValueString()
			entry.address, entry.valid = parseHostAddress(entry.spelling)
		}
		entries = append(entries, entry)
	}

	return entries, diags
}

// sshHostsByAddress indexes the known, valid entries by address.
func sshHostsByAddress(entries []sshHostEntry) map[netip.Addr]sshHostEntry {
	result := make(map[netip.Addr]sshHostEntry, len(entries))
	for _, entry := range entries {
		if entry.valid {
			result[entry.address] = entry
		}
	}

	return result
}

// newSSHHostsSet builds a server.ssh_hosts value.
func newSSHHostsSet(ctx context.Context, entries []sshHostEntry) (types.Set, diag.Diagnostics) {
	var diags diag.Diagnostics

	values := make([]attr.Value, 0, len(entries))
	for _, entry := range entries {
		value, valueDiags := NewSshHostsValue(SshHostsValue{}.AttributeTypes(ctx), map[string]attr.Value{
			"ip":   types.StringValue(entry.spelling),
			"name": types.StringValue(entry.name),
		})
		diags.Append(valueDiags...)
		if diags.HasError() {
			return types.SetNull(SshHostsValue{}.Type(ctx)), diags
		}
		values = append(values, value)
	}

	set, setDiags := types.SetValue(SshHostsValue{}.Type(ctx), values)
	diags.Append(setDiags...)

	return set, diags
}

// newSSHHostsAllSet builds a server.ssh_hosts_all value: each host under its
// entry's address in canonical form, with the entry's name.
func newSSHHostsAllSet(ctx context.Context, entries []sshHostEntry) (types.Set, diag.Diagnostics) {
	var diags diag.Diagnostics

	values := make([]attr.Value, 0, len(entries))
	for _, entry := range entries {
		value, valueDiags := NewSshHostsAllValue(SshHostsAllValue{}.AttributeTypes(ctx), map[string]attr.Value{
			"ip":   types.StringValue(entry.address.String()),
			"name": types.StringValue(entry.name),
		})
		diags.Append(valueDiags...)
		if diags.HasError() {
			return types.SetNull(SshHostsAllValue{}.Type(ctx)), diags
		}
		values = append(values, value)
	}

	set, setDiags := types.SetValue(SshHostsAllValue{}.Type(ctx), values)
	diags.Append(setDiags...)

	return set, diags
}

// ---------------------------------------------------------------------------
// The appliance's hosts
// ---------------------------------------------------------------------------

// hvmHost is a member of the cluster as Morpheus reports it.
type hvmHost struct {
	id            int64
	name          string
	status        string
	statusMessage string
	addresses     []netip.Addr // sshHost first, then the internal and external addresses
	created       *time.Time   // when the record was created, if the appliance says
}

// listHVMHosts reads the cluster's hosts.
func listHVMHosts(ctx context.Context, client *sdk.APIClient, clusterID int64) ([]hvmHost, error) {
	rows, err := fetchHVMInventory(ctx, client, clusterID, 0)
	if err != nil {
		return nil, fmt.Errorf("cluster %d: list hosts: %w", clusterID, err)
	}

	hosts := make([]hvmHost, 0, len(rows))
	addresses := map[netip.Addr]int64{}
	for _, server := range rows {
		memberCluster, err := inventoryClusterID(server)
		if err != nil || memberCluster != clusterID {
			return nil, fmt.Errorf("cannot verify host membership of cluster %d", clusterID)
		}
		if server.ComputeServerType == nil || server.ComputeServerType.Code == nil ||
			*server.ComputeServerType.Code != "mvmHost" {
			return nil, fmt.Errorf("cluster %d: inventory contains a non-HVM hypervisor", clusterID)
		}
		host := hvmHost{}
		if server.Id != nil {
			host.id = *server.Id
		}
		if server.Name != nil {
			host.name = *server.Name
		}
		if server.Status != nil {
			host.status = *server.Status
		}
		if server.StatusMessage.IsSet() && server.StatusMessage.Get() != nil {
			host.statusMessage = *server.StatusMessage.Get()
		}
		host.created = server.DateCreated
		for _, candidate := range []sdk.NullableString{server.SshHost, server.InternalIp, server.ExternalIp} {
			if !candidate.IsSet() || candidate.Get() == nil {
				continue
			}
			if address, ok := parseHostAddress(*candidate.Get()); ok && !slices.Contains(host.addresses, address) {
				host.addresses = append(host.addresses, address)
			}
		}
		if host.name == "" || len(host.addresses) == 0 {
			return nil, fmt.Errorf("cluster %d: host %d has no name or usable IP address", clusterID, host.id)
		}
		for _, address := range host.addresses {
			if other, exists := addresses[address]; exists && other != host.id {
				return nil, fmt.Errorf("cluster %d: address %s identifies more than one host", clusterID, address)
			}
			addresses[address] = host.id
		}
		hosts = append(hosts, host)
	}

	return hosts, nil
}

// findHVMHost returns the host with the given address, or nil.
func findHVMHost(hosts []hvmHost, address netip.Addr) *hvmHost {
	for i := range hosts {
		if slices.Contains(hosts[i].addresses, address) {
			return &hosts[i]
		}
	}

	return nil
}

// hvmHostReady reports whether a host has come up: nil when it has, a
// permanent error when it failed, another error while it is still coming up.
func hvmHostReady(host *hvmHost) error {
	if host == nil || host.status == "" {
		return errors.New("not yet registered")
	}
	if slices.Contains(hksWorkerFailedStatuses, host.status) {
		// Raw bootstrap output can contain credentials. Refer to authenticated
		// appliance history instead of copying it into Terraform diagnostics.
		return backoff.Permanent(fmt.Errorf("reached status %s; inspect the host's provisioning history in Morpheus", host.status))
	}
	if !slices.Contains(hksWorkerReadyStatuses, host.status) {
		return fmt.Errorf("not ready (status %s)", host.status)
	}

	return nil
}

// ---------------------------------------------------------------------------
// Read
// ---------------------------------------------------------------------------

// readHVMHostsIntoServer fills server.ssh_hosts and server.ssh_hosts_all of
// the state from the appliance. For a cluster that is not an HVM cluster,
// ssh_hosts is kept as planned and ssh_hosts_all is null.
//
// refresh says whether this is Read: only then may remove_unmanaged_nodes
// record the appliance's hosts over the configured ones (as drift); after
// Create or Update, ssh_hosts must be what was planned.
func readHVMHostsIntoServer(
	ctx context.Context,
	client *sdk.APIClient,
	clusterID int64,
	plan ClusterModel,
	refresh bool,
	server ServerValue,
) (ServerValue, []string, diag.Diagnostics) {
	var diags diag.Diagnostics

	server.SshHostsAll = types.SetNull(SshHostsAllValue{}.Type(ctx))
	if !usesHVMHosts(plan) {
		return server, nil, diags
	}
	eligible, err := hvmScalingLayout(ctx, client, plan.LayoutId.ValueInt64())
	if err != nil {
		diags.AddError("Cannot verify HVM layout", err.Error())

		return server, nil, diags
	}
	if !eligible {
		return server, nil, diags
	}

	authoritative := refresh && plan.RemoveUnmanagedNodes.ValueBool()
	managed, all, unmanaged, readDiags := readHVMHosts(ctx, client, clusterID, plan.Server.SshHosts, authoritative)
	diags.Append(readDiags...)
	if diags.HasError() {
		return server, nil, diags
	}
	if managed.IsNull() {
		// The hosts could not be read: keep the configured set.
		return server, nil, diags
	}

	// On a refresh, a host of the prior membership that the appliance no
	// longer has left the cluster outside Terraform.
	var departed []string
	if refresh {
		departed, diags = departedHVMHosts(ctx, plan.Server.SshHosts, managed)
		if diags.HasError() {
			return server, nil, diags
		}
	}

	if !refresh && !plan.Server.SshHostsAll.IsNull() && !plan.Server.SshHostsAll.IsUnknown() && !all.Equal(plan.Server.SshHostsAll) {
		// The apply's read differs from what the plan promised.
		plannedEntries, managedEntries := hvmHostsAllByAddress(plan.Server.SshHostsAll), hvmHostsAllByAddress(all)
		configured, configuredDiags := decodeSSHHosts(ctx, managed)
		diags.Append(configuredDiags...)
		if diags.HasError() {
			return server, nil, diags
		}
		managedAddresses := make(map[netip.Addr]bool, len(configured))
		for _, entry := range configured {
			managedAddresses[entry.address] = true
		}
		if outside, within := hostListDrift(plannedEntries, managedEntries, managedAddresses); len(within) == 0 && len(outside) > 0 {
			diags.AddAttributeWarning(hvmSSHHostsPath, "Cluster hosts differ from the plan",
				fmt.Sprintf("Cluster %d: ssh_hosts_all differs from what the plan showed by %s: a host joined or left "+
					"the cluster outside Terraform while the apply ran, or a host added to ssh_hosts is one the "+
					"appliance already listed under another of its addresses. ssh_hosts_all is recorded as planned; "+
					"the next refresh reports the cluster's hosts.", clusterID, strings.Join(outside, ", ")))
			all = plan.Server.SshHostsAll
		}
	}

	server.SshHosts = managed
	server.SshHostsAll = all
	if len(unmanaged) > 0 {
		diags.AddAttributeWarning(hvmSSHHostsPath, "Hosts outside the configuration",
			fmt.Sprintf("Cluster %d has %d host(s) that are not in server.ssh_hosts: %s. "+
				"They are left in place and listed in ssh_hosts_all. Add them to ssh_hosts to manage them, "+
				"or set remove_unmanaged_nodes = true to have the next apply remove them from the cluster.",
				clusterID, len(unmanaged), strings.Join(unmanaged, ", ")))
	}

	return server, departed, diags
}

// hvmHostsAllByAddress indexes an ssh_hosts_all value by address, each entry
// described as "ip (name)" so that a rename counts as a difference.
func hvmHostsAllByAddress(value types.Set) map[netip.Addr]string {
	result := map[netip.Addr]string{}
	if value.IsNull() || value.IsUnknown() {
		return result
	}
	for _, element := range value.Elements() {
		host, ok := element.(SshHostsAllValue)
		if !ok {
			continue
		}
		if address, valid := parseHostAddress(host.Ip.ValueString()); valid {
			result[address] = fmt.Sprintf("%s (%s)", host.Ip.ValueString(), host.Name.ValueString())
		}
	}

	return result
}

// departedHVMHosts names the hosts of prior that managed, the membership the
// appliance reports, no longer has.
func departedHVMHosts(ctx context.Context, prior, managed types.Set) ([]string, diag.Diagnostics) {
	priorEntries, diags := decodeSSHHosts(ctx, prior)
	managedEntries, managedDiags := decodeSSHHosts(ctx, managed)
	diags.Append(managedDiags...)
	if diags.HasError() {
		return nil, diags
	}
	present := sshHostsByAddress(managedEntries)
	var departed []string
	for _, entry := range priorEntries {
		if _, ok := present[entry.address]; !ok {
			departed = append(departed, fmt.Sprintf("%s (%s)", entry.address, entry.name))
		}
	}
	sort.Strings(departed)

	return departed, diags
}

// readHVMHosts reads the cluster's hosts from Morpheus and returns the
// ssh_hosts to record (managed), every host (all) and a description of the
// hosts that are not in prior (unmanaged). A configured host keeps its
// configured address spelling and takes the appliance's name, so a rename on
// the appliance shows as drift; in all it is listed under its configured
// address, whichever of its addresses the appliance reports first, so that a
// change to ssh_hosts finds it there (see hvmHostsAllPlan), and any other
// host under the address the appliance reports. managed is prior's hosts that the appliance
// still has, so a configured host that is gone shows as drift and is
// re-added, and a host Terraform never configured stays out of ssh_hosts and
// out of the next apply's removals; with authoritative set, managed is every
// host, so an unconfigured one shows in the plan as a removal. When the hosts
// cannot be read completely, an error prevents partial state adoption.
func readHVMHosts(
	ctx context.Context,
	client *sdk.APIClient,
	clusterID int64,
	prior types.Set,
	authoritative bool,
) (managed, all types.Set, unmanaged []string, diags diag.Diagnostics) {
	none := types.SetNull(SshHostsValue{}.Type(ctx))

	hosts, err := listHVMHosts(ctx, client, clusterID)
	if err != nil {
		diags.AddError("Cannot read HVM membership", err.Error())

		return none, types.SetNull(SshHostsAllValue{}.Type(ctx)), nil, diags
	}

	priorEntries, entryDiags := decodeSSHHosts(ctx, prior)
	diags.Append(entryDiags...)
	if diags.HasError() {
		return none, types.SetNull(SshHostsAllValue{}.Type(ctx)), nil, diags
	}
	configured := sshHostsByAddress(priorEntries)
	if err := validateHVMIdentities(hosts, configured, nil); err != nil {
		diags.AddError("Ambiguous HVM membership", err.Error())

		return none, types.SetNull(SshHostsAllValue{}.Type(ctx)), nil, diags
	}

	managedEntries := make([]sshHostEntry, 0, len(hosts))
	allEntries := make([]sshHostEntry, 0, len(hosts))
	for _, host := range hosts {
		if len(host.addresses) == 0 {
			continue
		}

		entry, known := sshHostEntry{}, false
		for _, address := range host.addresses {
			if match, ok := configured[address]; ok {
				entry, known = match, true

				break
			}
		}
		listed := sshHostEntry{address: host.addresses[0], spelling: host.addresses[0].String(), name: host.name, valid: true}
		if known {
			listed.address, listed.spelling = entry.address, entry.address.String()
		}
		allEntries = append(allEntries, listed)

		switch {
		case known:
			if slices.Contains(hksWorkerFailedStatuses, host.status) {
				diags.AddError("Managed HVM host failed",
					fmt.Sprintf("Host %d is failed; inspect its provisioning history in Morpheus.", host.id))

				return none, types.SetNull(SshHostsAllValue{}.Type(ctx)), nil, diags
			}
			entry.name = host.name
			managedEntries = append(managedEntries, entry)
		case authoritative || prior.IsNull():
			// The whole membership is the configured set; on import, too.
			managedEntries = append(managedEntries, sshHostEntry{
				address: host.addresses[0], spelling: host.addresses[0].String(), name: host.name, valid: true,
			})
		default:
			unmanaged = append(unmanaged, fmt.Sprintf("%s (%s)", host.addresses[0], host.name))
		}
	}

	managed, setDiags := newSSHHostsSet(ctx, managedEntries)
	diags.Append(setDiags...)
	all, allDiags := newSSHHostsAllSet(ctx, allEntries)
	diags.Append(allDiags...)
	sort.Strings(unmanaged)

	return managed, all, unmanaged, diags
}

// ---------------------------------------------------------------------------
// Update
// ---------------------------------------------------------------------------

// reconcileHVMHosts adds, renames and removes hosts so the cluster matches
// server.ssh_hosts.
//
// Hosts are matched by IP against what Morpheus reports, so a retry after a
// partial failure resumes where it stopped. Hosts are added before any is
// removed, so capacity never drops below what stays configured. A host is
// removed when the prior state has it and the plan does not: a host taken out
// of the configuration, or, with remove_unmanaged_nodes, a host the appliance
// had that the configuration never listed (the read puts those in the prior
// state, so the plan shows the removal before it happens). A host that still
// runs virtual machines is not removed.
func reconcileHVMHosts(
	ctx context.Context,
	client *sdk.APIClient,
	clusterID int64,
	prior, plan, config ClusterModel,
	private wodigest.PrivateState,
) diag.Diagnostics {
	var diags diag.Diagnostics
	eligible, err := hvmScalingLayout(ctx, client, plan.LayoutId.ValueInt64())
	if err != nil || !eligible {
		diags.AddError(hvmHostOperation, "Cannot establish an eligible HVM 2.0 Manual layout; no membership changes made.")

		return diags
	}

	priorEntries, priorDiags := decodeSSHHosts(ctx, prior.Server.SshHosts)
	diags.Append(priorDiags...)
	planEntries, planDiags := decodeSSHHosts(ctx, plan.Server.SshHosts)
	diags.Append(planDiags...)
	if diags.HasError() {
		return diags
	}
	priorHosts, desiredHosts := sshHostsByAddress(priorEntries), sshHostsByAddress(planEntries)

	var toAdd, toRemove, toRename []netip.Addr
	for address, entry := range desiredHosts {
		if before, ok := priorHosts[address]; !ok {
			toAdd = append(toAdd, address)
		} else if before.name != entry.name {
			toRename = append(toRename, address)
		}
	}
	for address := range priorHosts {
		if _, ok := desiredHosts[address]; !ok {
			toRemove = append(toRemove, address)
		}
	}
	for _, list := range [][]netip.Addr{toAdd, toRemove, toRename} {
		sort.Slice(list, func(i, j int) bool { return list[i].Less(list[j]) })
	}
	if len(toAdd) == 0 && len(toRemove) == 0 && len(toRename) == 0 {
		return diags
	}
	if len(toAdd) > 0 || len(toRemove) > 0 {
		// Hosts that left the cluster outside Terraform since the last
		// refresh may still be offboarding: let that settle first.
		if err := settleHVMDepartures(ctx, client, clusterID, private); err != nil {
			diags.AddError(hvmHostOperation, err.Error())

			return diags
		}
	}

	// With the configured set authoritative, a configured host that Morpheus
	// reports under another address looks like one host to add and one to
	// remove, and the removal would take a healthy hypervisor out. Refuse to
	// do both in one apply: additions first, removals in the next.
	if plan.RemoveUnmanagedNodes.ValueBool() && len(toAdd) > 0 && len(toRemove) > 0 {
		diags.AddAttributeError(path.Root("remove_unmanaged_nodes"), "Hosts to add and to remove in one apply",
			fmt.Sprintf("This apply would add %s and remove %s. With remove_unmanaged_nodes set, a configured "+
				"host that reports a different address looks like one of each, and the wrong host could be removed. "+
				"Apply the additions first and remove the others in a later apply, or check that the hosts to remove "+
				"are not the hosts to add under another address.",
				joinAddresses(toAdd), joinAddresses(toRemove)))

		return diags
	}

	hosts, err := listHVMHosts(ctx, client, clusterID)
	if err != nil {
		diags.AddError(hvmHostOperation, err.Error())

		return diags
	}

	if len(toAdd) > 0 {
		if err := validateHVMIdentities(hosts, desiredHosts, toRemove); err != nil {
			diags.AddAttributeError(hvmSSHHostsPath, "Ambiguous host reconciliation", err.Error())

			return diags
		}
		diags.Append(addHVMHosts(ctx, client, clusterID, plan, config, hosts, desiredHosts, toAdd)...)
		if diags.HasError() {
			return diags
		}
	}

	for _, address := range toRename {
		diags.Append(renameHVMHost(ctx, client, clusterID, hosts, address, desiredHosts[address].name)...)
		if diags.HasError() {
			return diags
		}
	}

	for _, address := range toRemove {
		// Re-resolve against a fresh complete inventory before every removal.
		// No address alias of a desired server may become a deletion target.
		current, err := listHVMHosts(ctx, client, clusterID)
		if err != nil {
			diags.AddError(hvmHostOperation, err.Error())

			return diags
		}
		if err := validateHVMIdentities(current, desiredHosts, []netip.Addr{address}); err != nil {
			diags.AddAttributeError(hvmSSHHostsPath, "Ambiguous host reconciliation", err.Error())

			return diags
		}
		diags.Append(removeHVMHost(ctx, client, clusterID, address, plan.EvacuateHostsOnRemoval.ValueBool())...)
		if diags.HasError() {
			return diags
		}
	}

	return diags
}

func validateHVMIdentities(hosts []hvmHost, desired map[netip.Addr]sshHostEntry, removals []netip.Addr) error {
	ids := map[int64]netip.Addr{}
	for address := range desired {
		if host := findHVMHost(hosts, address); host != nil {
			if other, exists := ids[host.id]; exists && other != address {
				return fmt.Errorf("addresses %s and %s refer to the same host %d", other, address, host.id)
			}
			ids[host.id] = address
		}
	}
	for _, address := range removals {
		if host := findHVMHost(hosts, address); host != nil {
			if desiredAddress, exists := ids[host.id]; exists {
				return fmt.Errorf("refusing to remove host %d: it remains desired through address %s", host.id, desiredAddress)
			}
		}
	}

	return nil
}

// addHVMHosts adds the hosts at the given addresses, one Add Worker call each,
// waiting for each to come up. A host the appliance already has (a retried
// apply) is only waited for.
func addHVMHosts(
	ctx context.Context,
	client *sdk.APIClient,
	clusterID int64,
	plan, config ClusterModel,
	hosts []hvmHost,
	desired map[netip.Addr]sshHostEntry,
	toAdd []netip.Addr,
) diag.Diagnostics {
	var diags diag.Diagnostics

	workerTypeID, err := hvmScalingWorkerType(ctx, client, plan.LayoutId.ValueInt64())
	if err != nil {
		diags.AddAttributeError(path.Root("layout_id"), "Cannot resolve eligible HVM host type", err.Error())

		return diags
	}

	for _, address := range toAdd {
		association, err := checkHVMSDNQuiescent(ctx, client, clusterID)
		if err != nil {
			diags.AddAttributeError(hvmSSHHostsPath, hvmSDNUnsettledSummary, err.Error())

			return diags
		}
		started := time.Now()
		entry := desired[address]
		if existing := findHVMHost(hosts, address); existing != nil {
			tflog.Info(ctx, "HVM host already in the cluster; waiting for it", map[string]any{
				"cluster": clusterID, "host": entry.spelling, "status": existing.status,
			})
		} else {
			tflog.Info(ctx, "adding HVM host", map[string]any{"cluster": clusterID, "host": entry.spelling, "name": entry.name})

			request := buildHVMHostRequest(plan, config.Server.SshPasswordWo, workerTypeID, entry)
			result, hresp, err := client.ClustersAPI.AddClusterWorker(ctx, clusterID).AddClusterWorkerRequest(request).Execute()
			if err := errfmt.CheckResponse(err, hresp); err != nil {
				diags.AddError(hvmHostOperation, fmt.Sprintf("cluster %d: add host %s failed. Inspect the appliance request history; "+
					"the response is withheld because it may echo SSH credentials.", clusterID, entry.spelling))

				return diags
			}
			if result == nil || (result.Success != nil && !*result.Success) {
				diags.AddError(hvmHostOperation, fmt.Sprintf("cluster %d: host add was refused or returned an empty response. "+
					"Inspect the appliance request history; response text may contain credentials.", clusterID))

				return diags
			}
		}

		if err := waitForHVMHost(ctx, client, clusterID, address, true, hvmHostAddTimeout); err != nil {
			diags.AddError(hvmHostOperation, fmt.Sprintf("cluster %d: add host %s: %s%s", clusterID, entry.spelling, err,
				clusterFailureDetail(ctx, client, clusterID, entry.name)))

			return diags
		}
		// Morpheus reports the host provisioned before its own post-provision
		// steps have run; they configure the host for the cluster, and on an
		// SDN-enabled cluster the SDN onboarding starts only once they are done.
		hosts, err := listHVMHosts(ctx, client, clusterID)
		if err != nil {
			diags.AddError(hvmHostOperation, fmt.Sprintf("cluster %d: add host %s: cannot read the added host: %s",
				clusterID, entry.spelling, err))

			return diags
		}
		added := findHVMHost(hosts, address)
		if added == nil {
			diags.AddError(hvmHostOperation, fmt.Sprintf("cluster %d: add host %s: the host is no longer listed after provisioning",
				clusterID, entry.spelling))

			return diags
		}
		if err := waitForHVMPostProvision(ctx, client, clusterID, added); err != nil {
			diags.AddError(hvmHostOperation, fmt.Sprintf("cluster %d: add host %s: %s", clusterID, entry.spelling, err))

			return diags
		}
		if association.enabled() {
			tflog.Info(ctx, "HVM host provisioned; waiting for the SDN plugin to register it", map[string]any{
				"cluster": clusterID, "host": entry.spelling,
			})
			if err := waitForHVMHostSDN(ctx, client, clusterID, address, association, started); err != nil {
				diags.AddAttributeError(hvmSSHHostsPath, "HVM host added but its SDN onboarding did not complete",
					fmt.Sprintf("cluster %d: host %s: %s", clusterID, entry.spelling, err))

				return diags
			}
		}
	}

	return diags
}

// buildHVMHostRequest is the Add Worker request for one existing machine. The
// host takes the cluster's SSH settings, plan and HVM configuration; the
// cloud is the cluster's, which the API defaults to.
func buildHVMHostRequest(
	plan ClusterModel,
	password types.String,
	serverTypeID int64,
	entry sshHostEntry,
) sdk.AddClusterWorkerRequest {
	server := plan.Server
	serverType := int32(serverTypeID) //nolint:gosec // Morpheus server type IDs are small
	nodeCount := int64(1)
	name := entry.name

	request := sdk.AddClusterWorkerRequestServer{
		Config:     sdkfuncs.NewHvmWorkerServerConfigAsAnyOf(hvmHostConfig(plan.ConfigHvm)),
		ServerType: &sdk.AddClusterWorkerRequestServerServerType{Id: &serverType},
		Name:       name,
		Hostname:   *sdk.NewNullableString(&name),
		Plan:       sdk.AddClusterWorkerRequestServerPlan{Id: server.ServicePlanId.ValueInt64Pointer()},
		NodeCount:  &nodeCount,
		SshHost:    sdk.PtrString(entry.spelling),
	}
	if !server.SshPort.IsNull() {
		request.SshPort = server.SshPort.ValueInt64Pointer()
	}
	if !server.SshUsername.IsNull() {
		request.SshUsername = server.SshUsername.ValueStringPointer()
	}
	// The key pair goes as sshKeyPair: the API turns it into
	// config.provisionKey itself, and also uses it for the connectivity check.
	if !server.SshKeyPairId.IsNull() {
		request.SshKeyPair = &sdk.AddClusterWorkerRequestServerSshKeyPair{Id: server.SshKeyPairId.ValueInt64Pointer()}
	}
	if server.SshKeyPairId.IsNull() && !password.IsNull() && !password.IsUnknown() {
		request.SshPassword = *sdk.NewNullableString(password.ValueStringPointer())
	}
	if !server.DataDevice.IsNull() {
		request.DataDevice = server.DataDevice.ValueStringPointer()
	}
	if !server.LvmEnabled.IsNull() {
		request.LvmEnabled = sdk.PtrString(onOff(server.LvmEnabled.ValueBool()))
	}
	if !server.SoftwareRaidEnabled.IsNull() {
		request.SoftwareRaid = server.SoftwareRaidEnabled.ValueBoolPointer()
	}
	if !server.ManagementNetInterface.IsNull() {
		request.Network = &sdk.AddClusterWorkerRequestServerNetwork{Name: server.ManagementNetInterface.ValueString()}
	}
	if !server.Visibility.IsNull() {
		request.Visibility = server.Visibility.ValueStringPointer()
	}
	if !server.NetworkDomain.IsNull() {
		request.NetworkDomain = *sdk.NewNullableString(server.NetworkDomain.ValueStringPointer())
	}

	return sdk.AddClusterWorkerRequest{Server: &request}
}

// hvmHostConfig is the HVM configuration a new host is given: the cluster's
// config_hvm, as the cluster create sends it.
func hvmHostConfig(value ConfigHvmValue) *sdk.AddClusterWorkerRequestServerConfigAnyOfOneOf6 {
	cfg := sdkfuncs.NewHvmWorkerServerConfig()

	set := func(target **string, source basetypes.StringValue) {
		if !source.IsNull() && !source.IsUnknown() {
			*target = source.ValueStringPointer()
		}
	}

	set(&cfg.CpuArch, value.CpuArch)
	set(&cfg.CpuModel, value.CpuModel)
	set(&cfg.PowerPolicy, value.PowerPolicy)
	set(&cfg.StorageInterfaceName, value.StorageInterfaceName)
	set(&cfg.ComputeInterfaceName, value.ComputeInterfaceName)
	set(&cfg.ComputeVlans, value.ComputeVlans)
	set(&cfg.OverlayInterfaceName, value.OverlayInterfaceName)
	set(&cfg.VirtSwitchName, value.VirtSwitchName)
	set(&cfg.Dns1, value.Dns1)
	set(&cfg.Dns2, value.Dns2)
	set(&cfg.Dns3, value.Dns3)
	set(&cfg.SearchDomain, value.SearchDomain)
	set(&cfg.Ntp1, value.Ntp1)
	set(&cfg.Ntp2, value.Ntp2)
	set(&cfg.Proxy, value.Proxy)
	set(&cfg.NoProxy, value.NoProxy)

	if !value.DynamicPlacement.IsNull() && !value.DynamicPlacement.IsUnknown() {
		cfg.DynamicPlacementMode = sdk.PtrString(onOff(value.DynamicPlacement.ValueBool()))
	}
	if !value.CreateUser.IsNull() && !value.CreateUser.IsUnknown() {
		cfg.CreateUser = value.CreateUser.ValueBoolPointer()
	}

	return cfg
}

// renameHVMHost gives the host at the given address its configured name.
func renameHVMHost(
	ctx context.Context,
	client *sdk.APIClient,
	clusterID int64,
	hosts []hvmHost,
	address netip.Addr,
	name string,
) diag.Diagnostics {
	var diags diag.Diagnostics

	host := findHVMHost(hosts, address)
	if host == nil {
		// Gone from the cluster: the next refresh shows it, and the apply
		// after that re-adds it under the new name.
		return diags
	}

	tflog.Info(ctx, "renaming HVM host", map[string]any{"cluster": clusterID, "host": address.String(), "name": name})

	request := sdk.UpdateHostRequest{Server: &sdk.UpdateHostRequestServer{Name: &name}}
	_, hresp, err := client.HostsAPI.UpdateHost(ctx, sdk.UpdateHostIdParameter{Int64: &host.id}).
		UpdateHostRequest(request).Execute()
	if err := errfmt.CheckResponse(err, hresp); err != nil {
		diags.AddError(hvmHostOperation, fmt.Sprintf("cluster %d: rename host %s to %q: %s", clusterID, address, name, err))

		return diags
	}

	return diags
}

// removeHVMHost takes the host at the given address out of the cluster. The
// cluster endpoint does not remove HVM members, so the host is removed as a
// server, which Morpheus does by deleting its record: the machine is kept,
// though on an SDN-enabled cluster the SDN plugin then uninstalls the
// host's dataplane and reverts its boot configuration in the background.
// A host that still runs virtual machines is refused, since Morpheus would
// delete the record from under them -- unless evacuate is set, in which case
// the host is put into maintenance mode, which migrates them, and removed
// once it is empty.
func removeHVMHost(
	ctx context.Context,
	client *sdk.APIClient,
	clusterID int64,
	address netip.Addr,
	evacuate bool,
) diag.Diagnostics {
	var diags diag.Diagnostics
	association, err := checkHVMSDNQuiescent(ctx, client, clusterID)
	if err != nil {
		diags.AddAttributeError(hvmSSHHostsPath, hvmSDNUnsettledSummary, err.Error())

		return diags
	}
	if err := requireHVMRemovalVisibility(ctx, client); err != nil {
		diags.AddError(hvmHostOperation, err.Error())

		return diags
	}

	hosts, err := listHVMHosts(ctx, client, clusterID)
	if err != nil {
		diags.AddError(hvmHostOperation, err.Error())

		return diags
	}

	host := findHVMHost(hosts, address)
	if host == nil {
		// Already gone, for example after a retried apply.
		return diags
	}
	if len(hosts) <= 1 {
		diags.AddError(hvmHostOperation, "Refusing to remove the last HVM hypervisor.")

		return diags
	}

	vms, err := hvmHostVMs(ctx, client, host.id)
	if err != nil {
		diags.AddError(hvmHostOperation, fmt.Sprintf("cluster %d: remove host %s: %s", clusterID, address, err))

		return diags
	}
	if len(vms) > 0 {
		if !evacuate {
			diags.AddAttributeError(hvmSSHHostsPath, "Host still runs virtual machines",
				fmt.Sprintf("Host %s (%s) runs %d virtual machine(s): %s. Migrate or remove them before removing the host, "+
					"or set evacuate_hosts_on_removal to have them migrated by maintenance mode.",
					address, host.name, len(vms), strings.Join(vms, ", ")))

			return diags
		}
		if err := evacuateHVMHost(ctx, client, host, vms); err != nil {
			diags.AddAttributeError(hvmSSHHostsPath, "Host could not be evacuated",
				fmt.Sprintf("Host %s (%s): %s", address, host.name, err))

			return diags
		}
	}

	tflog.Info(ctx, "removing HVM host", map[string]any{"cluster": clusterID, "host": address.String(), "server": host.id})

	result, hresp, err := client.HostsAPI.RemoveHost(ctx, sdk.UpdateHostIdParameter{Int64: &host.id}).
		RemoveResources("false").RemoveInstances("false").PreserveVolumes("true").ReleaseFloatingIps("false").Execute()
	if err := errfmt.CheckDeleted(result, err, hresp); err != nil {
		diags.AddError(hvmHostOperation, fmt.Sprintf("cluster %d: remove host %s (server %d): %s",
			clusterID, address, host.id, err))

		return diags
	}
	if hvmRemovalAwaitsApproval(result) {
		// A delete-approval policy: Morpheus accepted the request and holds it.
		diags.AddError(hvmHostOperation, fmt.Sprintf("cluster %d: remove host %s (server %d): the removal awaits approval "+
			"in Morpheus (a delete-approval policy applies). Approve it there, then apply again; the host stays in the "+
			"cluster until it is approved.", clusterID, address, host.id))

		return diags
	}

	if err := waitForHVMHostDeleted(ctx, client, host.id); err != nil {
		diags.AddError(hvmHostOperation, fmt.Sprintf("cluster %d: remove host %s: %s", clusterID, address, err))

		return diags
	}
	if err := settleHVMSDNRemoval(ctx, association, host.name); err != nil {
		diags.AddError(hvmHostOperation, fmt.Sprintf("cluster %d: remove host %s: %s", clusterID, address, err))
	}

	return diags
}

// hvmRemovalAwaitsApproval reports whether a host removal was accepted but
// held by a delete-approval policy: Morpheus then answers success with the
// message "Pending Delete Approval" and keeps the host.
func hvmRemovalAwaitsApproval(result *sdk.RemoveHost200Response) bool {
	return result != nil && result.Msg != nil && strings.Contains(strings.ToLower(*result.Msg), "approval")
}

// List absence alone is insufficient: a host can leave the cluster before
// its server record has finished deleting. Only a specific GET 404 is done.
func waitForHVMHostDeleted(ctx context.Context, client *sdk.APIClient, id int64) error {
	_, err := backoff.Retry(ctx, func() (struct{}, error) {
		response, httpResponse, err := client.HostsAPI.GetHost(ctx, sdk.GetHostIdParameter{Int64: &id}).Execute()
		if httpResponse != nil && httpResponse.StatusCode == http.StatusNotFound {
			return struct{}{}, nil
		}
		if err := errfmt.CheckResponse(err, httpResponse); err != nil {
			return struct{}{}, backoff.Permanent(err)
		}
		if response == nil || response.Server == nil || response.Server.Id == nil || *response.Server.Id != id {
			return struct{}{}, backoff.Permanent(errors.New("cannot verify deleted host identity"))
		}

		return struct{}{}, errHVMHostStillPresent
	}, backoff.WithBackOff(backoff.NewConstantBackOff(hvmHostPollInterval)), backoff.WithMaxElapsedTime(hvmHostRemoveTimeout))

	return err
}

// hvmHostVMs names the virtual machines running on a host.
func hvmHostVMs(ctx context.Context, client *sdk.APIClient, hostID int64) ([]string, error) {
	rows, err := fetchHVMInventory(ctx, client, 0, hostID)
	if err != nil {
		return nil, fmt.Errorf("list the virtual machines of host %d: %w", hostID, err)
	}

	names := make([]string, 0, len(rows))
	for _, server := range rows {
		// A missing parent in a filtered response is not evidence of emptiness.
		// Refuse rather than guess whether the appliance ignored the filter.
		if !server.ParentServer.IsSet() || server.ParentServer.Get() == nil ||
			server.ParentServer.Get().Id == nil {
			return nil, fmt.Errorf("cannot establish parent of server %d; host removal refused", *server.Id)
		}
		if *server.ParentServer.Get().Id != hostID {
			return nil, fmt.Errorf("child inventory returned a different parent; host removal refused")
		}
		if server.Name != nil && *server.Name != "" {
			names = append(names, *server.Name)
		} else {
			names = append(names, fmt.Sprintf("server %d (unnamed)", *server.Id))
		}
	}
	sort.Strings(names)

	return names, nil
}

// clusterFailureDetail points to authenticated appliance history. Script
// output and status messages can contain secrets, so none are copied here.
// A name match alone does not prove correlation with this operation: describe
// the result as a history entry, not the definitive cause of the current error.
func clusterFailureDetail(ctx context.Context, client *sdk.APIClient, clusterID int64, serverName string) string {
	resp, hresp, err := client.ClustersAPI.GetClusterHistory(ctx, clusterID).Max(hvmHistoryPageSize).Execute()
	if err := errfmt.CheckResponse(err, hresp); err != nil || resp == nil {
		return ""
	}

	for _, process := range resp.Processes {
		if process.Status == nil || *process.Status != clusterStatusFailed ||
			process.DisplayName == nil || *process.DisplayName != serverName || process.Id == nil || *process.Id <= 0 {
			continue
		}

		return fmt.Sprintf(". Inspect failed history entry %d in cluster %d in Morpheus; verify its timestamp matches this operation. "+
			"Script output is withheld because it may contain credentials.", *process.Id, clusterID)
	}

	return ""
}

// hvmHistoryPageSize is how much of a cluster's history is read when a
// failed add is looked for: the default page is the newest 25 processes,
// which a busy cluster can exceed between the add and its check.
const hvmHistoryPageSize int64 = 100

// hvmPostProvisionProcessType is the code of the process Morpheus runs after a
// host is provisioned: on an HVM 2.0 cluster the cluster configuration of the
// host (its cluster membership, its storage pools). The host keeps the status
// provisioned while it runs and when it fails; the failure shows only on the
// cluster and in its history, and no SDN onboarding is started for the host.
const hvmPostProvisionProcessType = "postProvisionServer"

// hvmPostProvisionTimeout bounds the wait for that process; hvmPostProvisionGrace
// is how long a provisioned host is given to show one before the appliance is
// taken to run none for it. Variables so tests can shorten them.
var (
	hvmPostProvisionTimeout = 15 * time.Minute
	hvmPostProvisionGrace   = 3 * time.Minute
)

var errHVMPostProvisionPending = errors.New("post-provision steps have not finished")

// hvmPostProvision is the newest post-provision process the cluster's history
// records for the server, or nil. A process is matched on the server's id,
// whenever it ran. An entry without one (an older appliance) is matched on
// the host's name, and only when it started after nameSince -- the time this
// host came to exist -- so that an earlier record's process under the same
// name is not taken for this host's; with nameSince nil, such entries are
// not matched at all.
func hvmPostProvision(
	ctx context.Context, client *sdk.APIClient, clusterID, serverID int64, serverName string, nameSince *time.Time,
) (*sdk.GetClusterHistory200ResponseAllOfProcessesInner, error) {
	resp, hresp, err := client.ClustersAPI.GetClusterHistory(ctx, clusterID).Max(hvmHistoryPageSize).Execute()
	if err := errfmt.CheckResponse(err, hresp); err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("empty cluster history")
	}

	var latest *sdk.GetClusterHistory200ResponseAllOfProcessesInner
	for i := range resp.Processes {
		process := &resp.Processes[i]
		if process.Id == nil || process.StartDate == nil || process.ProcessType == nil ||
			process.ProcessType.Code == nil || *process.ProcessType.Code != hvmPostProvisionProcessType {
			continue
		}
		if id := process.ServerId.Get(); id != nil {
			if *id != serverID {
				continue
			}
		} else if nameSince == nil || process.DisplayName == nil || *process.DisplayName != serverName ||
			process.StartDate.Before(*nameSince) {
			continue
		}
		if latest == nil || process.StartDate.After(*latest.StartDate) {
			latest = process
		}
	}

	return latest, nil
}

// hvmHostAddFailed reports whether the server's newest post-provision process
// failed, and that process's ID. Morpheus emits no ADD_WORKER for such a host,
// so no integration work is in flight for it. created is when the server's
// record was created: a history entry that names the host but not its id is
// this host's only if it started after that, so an earlier host's failure
// under the same name does not pass for this one's.
func hvmHostAddFailed(
	ctx context.Context, client *sdk.APIClient, clusterID, serverID int64, serverName string, created *time.Time,
) (int64, bool) {
	process, err := hvmPostProvision(ctx, client, clusterID, serverID, serverName, created)
	if err != nil || process == nil || process.Status == nil || *process.Status != clusterStatusFailed {
		return 0, false
	}

	return *process.Id, true
}

// waitForHVMPostProvision waits for Morpheus's post-provision process for a
// newly provisioned host to complete, on every cluster: the host reports
// provisioned before it runs. A failed process ends the add with its history
// entry. A host that shows no such process within hvmPostProvisionGrace of
// being provisioned is taken as complete: the appliance runs none for it.
// A history entry that names the host but not its id is this host's if it
// started after the host's record was created -- so a retried add, waiting
// for a host an earlier apply added, still finds that add's process.
func waitForHVMPostProvision(ctx context.Context, client *sdk.APIClient, clusterID int64, host *hvmHost) error {
	provisioned := time.Now()
	seen := false
	_, err := backoff.Retry(ctx, func() (struct{}, error) {
		process, err := hvmPostProvision(ctx, client, clusterID, host.id, host.name, host.created)
		if err != nil {
			return struct{}{}, err
		}
		if process == nil {
			if !seen && time.Since(provisioned) >= hvmPostProvisionGrace {
				return struct{}{}, nil
			}

			return struct{}{}, errHVMPostProvisionPending
		}
		seen = true
		switch {
		case process.Status == nil:
			return struct{}{}, errHVMPostProvisionPending
		case *process.Status == clusterStatusFailed:
			return struct{}{}, backoff.Permanent(fmt.Errorf("Morpheus's post-provision steps failed (history entry %d); "+
				"the host is in the cluster but not configured. Remove it -- in Morpheus, or by applying with "+
				"remove_unmanaged_nodes set -- and add it again. Script output is withheld because it may contain credentials.",
				*process.Id))
		case *process.Status == "complete":
			return struct{}{}, nil
		default:
			return struct{}{}, errHVMPostProvisionPending
		}
	}, backoff.WithBackOff(backoff.NewConstantBackOff(hvmHostPollInterval)), backoff.WithMaxElapsedTime(hvmPostProvisionTimeout))
	if errors.Is(err, errHVMPostProvisionPending) {
		return fmt.Errorf("Morpheus's post-provision steps for the host had not finished within %s; inspect the cluster's "+
			"history in Morpheus, then apply again once they have", hvmPostProvisionTimeout)
	}

	return err
}

// waitForHVMHost polls until the host with the given address is ready
// (present) or gone (!present), for at most maxElapsed; the caller's context
// bounds the wait as well. A removed host that is still there at the end is
// reported as errHVMHostStillPresent.
func waitForHVMHost(
	ctx context.Context,
	client *sdk.APIClient,
	clusterID int64,
	address netip.Addr,
	present bool,
	maxElapsed time.Duration,
) error {
	_, err := backoff.Retry(ctx, func() (struct{}, error) {
		hosts, err := listHVMHosts(ctx, client, clusterID)
		if err != nil {
			return struct{}{}, err
		}

		host := findHVMHost(hosts, address)
		if !present {
			if host != nil {
				return struct{}{}, errHVMHostStillPresent
			}

			return struct{}{}, nil
		}

		return struct{}{}, hvmHostReady(host)
	}, backoff.WithBackOff(backoff.NewConstantBackOff(hvmHostPollInterval)), backoff.WithMaxElapsedTime(maxElapsed))

	return err
}

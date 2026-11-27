// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v5"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/wodigest"
)

// SDN (CN2) on an HVM cluster is run by the SDN plugin through Morpheus's
// cluster events. When a host has been provisioned the appliance emits
// ADD_WORKER and, when a host's record is deleted, REMOVE_WORKER; both are
// queued and run in the background, so a host is reported provisioned before
// its SDN dataplane is installed and registered, and its record is gone
// before its dataplane is removed. Nothing in the API says whether either
// finished; the plugin records success as keys in the host's config and
// records failure only in the appliance log, except that a failed dataplane
// pre-flight also raises an alarm.
//
// Membership changes are therefore made one at a time, each on a cluster
// whose SDN is settled: no plugin operation in progress and every member
// fully registered. An added host is waited for until the plugin has
// registered it; a removed host is followed by a quiet period for the
// plugin's offboarding. Resource-preservation flags do not suppress either.
const (
	// sdnAlarmCategoryPrefix is how the SDN plugin categorises its alarms:
	// "sdn.alarm.<network server ID>".
	sdnAlarmCategoryPrefix = "sdn.alarm."
	// sdnPreflightAlarmName is the alarm the plugin raises when a host fails
	// the dataplane pre-flight checks, suffixed " on <host name>".
	sdnPreflightAlarmName = "SDN Dataplane Pre-flight Failure"
)

// The SDN waits are variables so tests can shorten them.
var (
	// hvmSDNOnboardTimeout bounds the wait for the SDN plugin to register
	// a host it has been told to onboard: on a prepared host the dataplane is
	// installed and registered in about a minute; package downloads and
	// certificate installation make it longer.
	hvmSDNOnboardTimeout = 20 * time.Minute

	// hvmSDNOffboardGrace is how long a host's removal is followed by a quiet
	// period on an SDN-enabled cluster: the plugin stops and removes the
	// host's dataplane and deletes its controller registration in the
	// background, after the record is gone (observed to take 5-15 seconds).
	hvmSDNOffboardGrace = 2 * time.Minute
)

var errHVMSDNNotRegistered = errors.New("not yet registered with the SDN controller")

// hvmSDNUnsettledSummary heads the diagnostics for a membership change
// refused because the cluster's SDN is not settled.
const hvmSDNUnsettledSummary = "HVM membership cannot change while the cluster's SDN is unsettled"

// hvmSDNAssociation is the SDN association of a cluster, as the plugin
// records it in the cluster's config.
type hvmSDNAssociation struct {
	status          string // cn2Status: disabled, enabled, provisioning, deprovisioning
	networkServerID string // cn2NetworkServerId: the SDN network server (controller)
	operation       string // cn2Operation/cn2OperationPhase while a plugin operation runs
	otherMarkers    bool   // any other SDN key on the cluster
}

// enabled reports whether SDN is enabled on the cluster, so that the plugin
// onboards every added host and offboards every removed one.
func (a hvmSDNAssociation) enabled() bool {
	return strings.EqualFold(strings.TrimSpace(a.status), "enabled")
}

func readHVMSDNAssociation(config map[string]any) hvmSDNAssociation {
	text := func(name string) string {
		switch v := config[name].(type) {
		case string:
			return strings.TrimSpace(v)
		case nil:
			return ""
		default:
			return fmt.Sprint(v)
		}
	}

	association := hvmSDNAssociation{
		status:          text("cn2Status"),
		networkServerID: text("cn2NetworkServerId"),
		operation:       text("cn2Operation"),
	}
	if association.operation == "" {
		association.operation = text("cn2OperationPhase")
	}
	for _, name := range []string{"cn2Networks", "sdnNetworkServerId", "sdnEnabled"} {
		if hasSDNMarker(config[name]) {
			association.otherMarkers = true
		}
	}

	return association
}

// hvmHostSDN is the SDN state of one host, as the plugin stamps it. The
// plugin writes vtep_ip and sdn_hostname once the host's virtual router is
// registered with the controller and, when the whole onboarding succeeded,
// the sdn_installed_* stamps.
type hvmHostSDN struct {
	vtepIP       string
	hostname     string
	controllerID string
	stampedAt    string
	otherMarkers bool // versions, a reservation, the vhost0 interface, the SDN tag
}

// registeredWith reports whether the plugin finished onboarding the host
// with the given controller.
func (h hvmHostSDN) registeredWith(networkServerID string) bool {
	return h.vtepIP != "" && h.stampedAt != "" && networkServerID != "" && h.controllerID == networkServerID
}

// any reports whether the host carries any SDN state at all.
func (h hvmHostSDN) any() bool {
	return h.vtepIP != "" || h.controllerID != "" || h.stampedAt != "" || h.otherMarkers
}

// hasSDNMarker is deliberately conservative about unknown representations:
// malformed/nonempty values cannot establish that SDN is absent.
func hasSDNMarker(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case float64:
		return v != 0
	case int:
		return v != 0
	case int64:
		return v != 0
	case string:
		return strings.TrimSpace(v) != ""
	default:
		return true
	}
}

func readHVMHostSDN(host *sdk.GetHost200ResponseServer) hvmHostSDN {
	var state hvmHostSDN
	text := func(name string) string {
		if host.Config == nil {
			return ""
		}
		switch v := host.Config.AdditionalProperties[name].(type) {
		case string:
			return strings.TrimSpace(v)
		case nil:
			return ""
		default:
			return fmt.Sprint(v)
		}
	}
	state.vtepIP = text("vtep_ip")
	state.hostname = text("sdn_hostname")
	state.controllerID = text("sdn_installed_controller_id")
	state.stampedAt = text("sdn_installed_stamped_at")

	if host.Config != nil {
		// The plugin keeps sdn_hostname and a zero reservation after a full
		// offboard; neither alone shows a remaining association.
		for _, name := range []string{
			"sdn_installed_plugin_version", "sdn_installed_controller_version", "sdn_memory_reserved", "sdnEnabled",
		} {
			if hasSDNMarker(host.Config.AdditionalProperties[name]) {
				state.otherMarkers = true
			}
		}
	}
	if hasSDNMarker(host.AdditionalProperties["sdnEnabled"]) {
		state.otherMarkers = true
	}
	for _, nic := range host.Interfaces {
		if nic.Name != nil && *nic.Name == "vhost0" {
			state.otherMarkers = true
		}
	}
	for _, tag := range host.Tags {
		if name, ok := tag["name"].(string); ok && name == "VME-SDN" {
			state.otherMarkers = true
		}
	}

	return state
}

// getHVMHostSDN reads one host's SDN state, with its name and when its record
// was created. A host whose config or interfaces the appliance does not
// return cannot be judged.
func getHVMHostSDN(ctx context.Context, client *sdk.APIClient, id int64) (hvmHostSDN, string, *time.Time, error) {
	response, httpResponse, err := client.HostsAPI.GetHost(ctx, sdk.GetHostIdParameter{Int64: &id}).Execute()
	if err := errfmt.CheckResponse(err, httpResponse); err != nil || response == nil || response.Server == nil ||
		response.Server.Id == nil || *response.Server.Id != id || response.Server.Config == nil ||
		response.Server.Interfaces == nil {
		return hvmHostSDN{}, "", nil, fmt.Errorf("cannot read the SDN configuration and interfaces of host %d", id)
	}
	for _, nic := range response.Server.Interfaces {
		if nic.Name == nil || strings.TrimSpace(*nic.Name) == "" {
			return hvmHostSDN{}, "", nil, fmt.Errorf("cannot identify the interfaces of host %d", id)
		}
	}
	name := ""
	if response.Server.Name != nil {
		name = *response.Server.Name
	}

	return readHVMHostSDN(response.Server), name, response.Server.DateCreated, nil
}

// getHVMSDNAssociation reads the cluster's SDN association from its config.
func getHVMSDNAssociation(ctx context.Context, client *sdk.APIClient, clusterID int64) (hvmSDNAssociation, error) {
	response, httpResponse, err := client.ClustersAPI.GetCluster(ctx, clusterID).Execute()
	if err := errfmt.CheckResponse(err, httpResponse); err != nil || response == nil || response.Cluster == nil ||
		response.Cluster.Id == nil || *response.Cluster.Id != clusterID || response.Cluster.Config == nil {
		return hvmSDNAssociation{}, errors.New("cannot verify the cluster's SDN association; membership change refused")
	}

	return readHVMSDNAssociation(response.Cluster.Config), nil
}

// checkHVMSDNQuiescent decides whether the cluster's membership may change
// now, and returns the cluster's SDN association so the change can be
// followed through. It refuses while the plugin is mid-operation, while any
// member's onboarding is unfinished or failed, and when SDN state remains
// on a cluster that is not SDN-enabled; a cluster or host the appliance does
// not fully describe is refused too.
func checkHVMSDNQuiescent(ctx context.Context, client *sdk.APIClient, clusterID int64) (hvmSDNAssociation, error) {
	association, err := getHVMSDNAssociation(ctx, client, clusterID)
	if err != nil {
		return hvmSDNAssociation{}, err
	}

	switch {
	case association.operation != "":
		return association, fmt.Errorf("an SDN plugin operation (%s) is in progress on the cluster; "+
			"wait for it to finish before changing membership", association.operation)
	case association.enabled():
		if association.networkServerID == "" {
			return association, errors.New("SDN is enabled on the cluster but no SDN controller is recorded; " +
				"repair the SDN association with the SDN plugin before changing membership")
		}
	case association.status == "" || strings.EqualFold(association.status, "disabled"):
		if association.networkServerID != "" || association.otherMarkers {
			return association, errors.New("the cluster still carries an SDN association although SDN is not enabled; " +
				"complete the SDN plugin's offboard before changing membership")
		}
	default:
		return association, fmt.Errorf("the cluster's SDN is %s; wait for the SDN plugin to finish before changing membership",
			association.status)
	}

	hosts, err := listHVMHosts(ctx, client, clusterID)
	if err != nil {
		return association, errors.New("cannot verify the members' SDN state; membership change refused")
	}
	for _, host := range hosts {
		state, name, created, err := getHVMHostSDN(ctx, client, host.id)
		if err != nil {
			return association, fmt.Errorf("%s; membership change refused", err)
		}
		switch {
		case association.enabled() && !state.registeredWith(association.networkServerID):
			// A host whose add failed in Morpheus's post-provision steps was
			// never handed to the SDN plugin: nothing is in flight for it, and
			// it carries no SDN state. It can be removed, or left alone.
			if _, failed := hvmHostAddFailed(ctx, client, clusterID, host.id, name, created); failed && !state.any() {
				continue
			}

			return association, fmt.Errorf("host %d (%s) is not fully registered with the cluster's SDN controller: "+
				"its SDN onboarding is in progress or failed. Wait for it, or recover the host with the SDN plugin, "+
				"before changing membership", host.id, name)
		case !association.enabled() && state.any():
			return association, fmt.Errorf("host %d (%s) carries SDN state although SDN is not enabled on the cluster; "+
				"complete the SDN plugin's offboard of the host before changing membership", host.id, name)
		}
	}

	return association, nil
}

// waitForHVMHostSDN waits, after a host has been provisioned into an
// SDN-enabled cluster, for the SDN plugin to finish onboarding it: the host
// is registered once the plugin has recorded its VTEP address and installed
// controller. A pre-flight alarm the plugin raised for the host since the
// add started ends the wait at once; any other failure is only in the
// appliance log, so it surfaces as the timeout.
func waitForHVMHostSDN(
	ctx context.Context,
	client *sdk.APIClient,
	clusterID int64,
	address netip.Addr,
	association hvmSDNAssociation,
	started time.Time,
) error {
	hosts, err := listHVMHosts(ctx, client, clusterID)
	if err != nil {
		return err
	}
	host := findHVMHost(hosts, address)
	if host == nil {
		return errors.New("host left the cluster before its SDN onboarding completed")
	}
	id, name := host.id, host.name

	_, err = backoff.Retry(ctx, func() (struct{}, error) {
		state, _, _, err := getHVMHostSDN(ctx, client, id)
		if err != nil {
			return struct{}{}, err
		}
		if state.registeredWith(association.networkServerID) {
			return struct{}{}, nil
		}
		if alarm := sdnPreflightAlarm(ctx, client, association.networkServerID, name, started); alarm != "" {
			return struct{}{}, backoff.Permanent(fmt.Errorf("the SDN plugin raised %s; the host is in the cluster "+
				"but not registered with the SDN controller. Resolve the alarm and recover the host with the SDN plugin "+
				"before changing membership again", alarm))
		}

		return struct{}{}, errHVMSDNNotRegistered
	}, backoff.WithBackOff(backoff.NewConstantBackOff(hvmHostPollInterval)), backoff.WithMaxElapsedTime(hvmSDNOnboardTimeout))
	if errors.Is(err, errHVMSDNNotRegistered) {
		return fmt.Errorf("the SDN plugin did not register the host with the SDN controller within %s; the host is in the "+
			"cluster but its SDN onboarding is unfinished or failed. Inspect the appliance log for the host and recover it "+
			"with the SDN plugin before changing membership again", hvmSDNOnboardTimeout)
	}

	return err
}

// sdnPreflightAlarm names a pre-flight failure alarm the SDN plugin raised
// for the host since the operation started, or returns "". The alarm list
// is best-effort: an appliance that refuses it leaves the wait to its
// timeout.
func sdnPreflightAlarm(ctx context.Context, client *sdk.APIClient, networkServerID, hostName string, since time.Time) string {
	response, httpResponse, err := client.HealthAPI.ListHealthAlarms(ctx).Phrase(hostName).Max(200).Execute()
	if err := errfmt.CheckResponse(err, httpResponse); err != nil || response == nil {
		tflog.Warn(ctx, "cannot list appliance alarms; relying on the SDN onboarding timeout", map[string]any{"host": hostName})

		return ""
	}
	wanted := sdnPreflightAlarmName + " on " + hostName
	for _, alarm := range response.Alarms {
		if alarm.Name == nil || *alarm.Name != wanted || alarm.Id == nil {
			continue
		}
		if category := alarm.Category.Get(); category == nil || *category != sdnAlarmCategoryPrefix+networkServerID {
			continue
		}
		raised := alarm.StartDate.Get()
		if raised == nil || raised.Before(since.Add(-2*time.Minute)) {
			// An older alarm belongs to an earlier attempt; one without a
			// start time cannot be attributed to this one.
			continue
		}

		return fmt.Sprintf("alarm %d %q at %s", *alarm.Id, wanted, raised.UTC().Format(time.RFC3339))
	}

	return ""
}

// hvmDeparturesKey is the private-state key under which a refresh records
// that managed hosts had left the cluster since the previous refresh.
const hvmDeparturesKey = "hvm_hosts_departed"

// hvmDepartures is that record: which hosts, and when the refresh noticed.
type hvmDepartures struct {
	Noticed time.Time `json:"noticed"`
	Hosts   []string  `json:"hosts"`
}

// loadHVMDepartures reads the record, or nil when there is none.
func loadHVMDepartures(ctx context.Context, private wodigest.PrivateState) (*hvmDepartures, error) {
	raw, diags := private.GetKey(ctx, hvmDeparturesKey)
	if diags.HasError() {
		return nil, errors.New(diags.Errors()[0].Detail())
	}
	if len(raw) == 0 {
		return nil, nil //nolint:nilnil // no record is not an error
	}
	var departures hvmDepartures
	if err := json.Unmarshal(raw, &departures); err != nil {
		return nil, fmt.Errorf("cannot read the record of departed hosts: %w", err)
	}

	return &departures, nil
}

// noteHVMDepartures records, for the next membership change, the managed
// hosts a refresh found gone from the cluster -- a removal approved in
// Morpheus after the apply that requested it, or one made by hand. Their
// offboarding started at an unknown time since the previous refresh, so the
// record carries the time it was noticed and the next change counts the
// whole quiet period from there (see settleHVMDepartures). A record stands
// until that change has settled it: a refresh that finds no further
// departure keeps it -- the state it is compared against may already
// reflect the departure, after a refresh-only apply -- and drops it only
// once its quiet period has passed on its own. New departures join an
// existing record, which then counts from the newest.
func noteHVMDepartures(ctx context.Context, private wodigest.PrivateState, departed []string) diag.Diagnostics {
	var diags diag.Diagnostics
	existing, err := loadHVMDepartures(ctx, private)
	if err != nil {
		diags.AddError("Cannot read the record of departed HVM hosts", err.Error())

		return diags
	}
	switch {
	case len(departed) > 0:
		if existing != nil {
			for _, host := range existing.Hosts {
				if !slices.Contains(departed, host) {
					departed = append(departed, host)
				}
			}
			sort.Strings(departed)
		}
		tflog.Info(ctx, "managed HVM hosts have left the cluster since the last refresh", map[string]any{"hosts": departed})
		record, err := json.Marshal(hvmDepartures{Noticed: time.Now().UTC(), Hosts: departed})
		if err != nil {
			diags.AddError("Cannot record HVM host departures", err.Error())

			return diags
		}

		return private.SetKey(ctx, hvmDeparturesKey, record)
	case existing != nil && time.Since(existing.Noticed) >= hvmSDNOffboardGrace:
		// Nothing left to wait for.
		return private.SetKey(ctx, hvmDeparturesKey, nil)
	default:
		return diags
	}
}

// settleHVMDepartures gives the SDN plugin its quiet period for the hosts a
// refresh found gone (see noteHVMDepartures) before the membership changes
// again, so that an add or a removal does not overlap their offboarding. The
// record is cleared once settled; a cluster without SDN has nothing to wait
// for.
func settleHVMDepartures(ctx context.Context, client *sdk.APIClient, clusterID int64, private wodigest.PrivateState) error {
	departures, err := loadHVMDepartures(ctx, private)
	if err != nil || departures == nil {
		return err
	}
	association, err := getHVMSDNAssociation(ctx, client, clusterID)
	if err != nil {
		return err
	}
	if remaining := hvmSDNOffboardGrace - time.Since(departures.Noticed); association.enabled() && remaining > 0 {
		tflog.Info(ctx, "waiting for the SDN plugin to offboard hosts that left the cluster outside Terraform", map[string]any{
			"hosts": departures.Hosts, "grace": remaining.Round(time.Second).String(),
		})
		timer := time.NewTimer(remaining)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	if diags := private.SetKey(ctx, hvmDeparturesKey, nil); diags.HasError() {
		return errors.New(diags.Errors()[0].Detail())
	}

	return nil
}

// settleHVMSDNRemoval gives the SDN plugin time to offboard a removed host
// after its record is gone. The record carries nothing afterwards, so the
// wait is the quiet period itself.
func settleHVMSDNRemoval(ctx context.Context, association hvmSDNAssociation, hostName string) error {
	if !association.enabled() {
		return nil
	}
	tflog.Info(ctx, "waiting for the SDN plugin to offboard the removed host", map[string]any{
		"host": hostName, "grace": hvmSDNOffboardGrace.String(),
	})
	timer := time.NewTimer(hvmSDNOffboardGrace)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

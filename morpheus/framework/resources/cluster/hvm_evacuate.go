// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cluster

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v5"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
)

// hvmHostEvacuateTimeout bounds the wait for maintenance mode to migrate a
// host's virtual machines off it. A variable so tests can shorten it.
var hvmHostEvacuateTimeout = 30 * time.Minute

var (
	errHVMHostNotEmpty          = errors.New("host still runs virtual machines")
	errHVMMaintenanceUnrecorded = errors.New("host is not yet recorded in maintenance")
	errHVMMaintenancePending    = errors.New("maintenance mode has not started")
)

// Morpheus queues a maintenance-mode request: the host keeps its status until
// the job starts, reports hvmHostStatusMaintenancing while the job migrates
// its guests, and is recorded with hvmHostStatusMaintenance and the
// maintenance flag together once the job has finished. A job that fails puts
// the host back to provisioned, with the flag off.
const (
	hvmHostStatusMaintenancing = "maintenancing"
	hvmHostStatusMaintenance   = "maintenance"
)

// hvmMaintenanceState is what a host reports about its maintenance mode.
type hvmMaintenanceState struct {
	inMaintenance bool
	status        string
	message       string
}

func (s hvmMaintenanceState) String() string {
	text := "status " + s.status
	if s.message != "" {
		text += ": " + s.message
	}

	return text
}

// recorded reports whether Morpheus has finished putting the host into
// maintenance mode.
func (s hvmMaintenanceState) recorded() bool {
	return s.inMaintenance && s.status == hvmHostStatusMaintenance
}

// readHVMMaintenanceState reads the host's maintenance flag, status and
// status message.
func readHVMMaintenanceState(ctx context.Context, client *sdk.APIClient, id int64) (hvmMaintenanceState, error) {
	response, httpResponse, err := client.HostsAPI.GetHost(ctx, sdk.GetHostIdParameter{Int64: &id}).Execute()
	if err := errfmt.CheckResponse(err, httpResponse); err != nil {
		return hvmMaintenanceState{}, err
	}
	if response == nil || response.Server == nil {
		return hvmMaintenanceState{}, errors.New("empty host response")
	}
	server := response.Server
	state := hvmMaintenanceState{
		inMaintenance: server.MaintenanceMode.IsSet() && server.MaintenanceMode.Get() != nil && *server.MaintenanceMode.Get(),
	}
	if server.Status != nil {
		state.status = *server.Status
	}
	if message := server.StatusMessage.Get(); message != nil {
		state.message = *message
	}

	return state, nil
}

// evacuateHVMHost empties a host that is about to be removed: Morpheus's
// maintenance mode migrates the host's virtual machines, powered-off ones
// included, to the cluster's other hosts. Morpheus refuses the request for a
// host with a pinned virtual machine; that refusal is reported as it is.
// The request is queued: the job then refuses virtual machines on local
// storage that are not shut down, or a cluster without the capacity, by
// failing -- the host is back out of maintenance mode -- which is reported as
// soon as it is seen, with Morpheus's message. The host is removed only once
// it is empty and Morpheus has recorded it in maintenance. A host that is not
// empty when the wait ends is reported with the state it is in, so the
// migrations already made stand and the operator can finish or undo them.
func evacuateHVMHost(ctx context.Context, client *sdk.APIClient, host *hvmHost, vms []string) error {
	tflog.Info(ctx, "evacuating HVM host before its removal", map[string]any{
		"host": host.name, "server": host.id, "virtual_machines": len(vms),
	})

	state, err := readHVMMaintenanceState(ctx, client, host.id)
	if err != nil {
		return fmt.Errorf("cannot read the host before evacuating it: %w", err)
	}

	switch {
	case state.recorded():
		tflog.Info(ctx, "HVM host is already in maintenance mode; waiting for it to empty", map[string]any{"host": host.name})
	case state.status == hvmHostStatusMaintenancing:
		// A previous request's job is still running: do not queue another.
		tflog.Info(ctx, "HVM host is entering maintenance mode already; waiting for it", map[string]any{"host": host.name})
	default:
		request := sdk.EnableMaintenanceModeRequest{
			Server: &sdk.EnableMaintenanceModeRequestServer{MovePoweredOff: sdk.PtrBool(true)},
		}
		_, httpResponse, err := client.HostsAPI.EnableMaintenanceMode(ctx, sdk.UpdateHostIdParameter{Int64: &host.id}).
			EnableMaintenanceModeRequest(request).Execute()
		if err := errfmt.CheckResponse(err, httpResponse); err != nil {
			return fmt.Errorf("Morpheus refused to put the host into maintenance mode: %w. "+
				"Migrate or shut down the virtual machines it names, then apply again", err)
		}
	}

	remaining := vms
	// The job has been seen running, or its result recorded -- on the initial
	// read already, when a previous apply's job was running: should it fail
	// before the first poll, that is a failure, not a request still queued.
	started := state.recorded() || state.status == hvmHostStatusMaintenancing
	_, err = backoff.Retry(ctx, func() (struct{}, error) {
		current, err := readHVMMaintenanceState(ctx, client, host.id)
		if err != nil {
			return struct{}{}, err
		}
		state = current
		guests, err := hvmHostVMs(ctx, client, host.id)
		if err != nil {
			return struct{}{}, err
		}
		remaining = guests
		switch {
		case state.recorded():
			started = true
			if len(guests) > 0 {
				return struct{}{}, errHVMHostNotEmpty
			}

			return struct{}{}, nil
		case state.status == hvmHostStatusMaintenancing:
			started = true

			return struct{}{}, errHVMHostNotEmpty
		case started:
			// The job ran and the host is out of maintenance mode again: it failed.
			return struct{}{}, backoff.Permanent(fmt.Errorf("Morpheus could not put the host into maintenance mode (%s); "+
				"%d virtual machine(s) remain (%s). Deal with them, then apply again",
				state, len(remaining), strings.Join(remaining, ", ")))
		case len(guests) == 0 && state.inMaintenance:
			// Flag set, status not yet recorded.
			return struct{}{}, errHVMMaintenanceUnrecorded
		default:
			// Queued, not yet picked up.
			return struct{}{}, errHVMMaintenancePending
		}
	}, backoff.WithBackOff(backoff.NewConstantBackOff(hvmHostPollInterval)), backoff.WithMaxElapsedTime(hvmHostEvacuateTimeout))
	switch {
	case errors.Is(err, errHVMHostNotEmpty):
		return fmt.Errorf("maintenance mode did not migrate every virtual machine within %s; %d remain (%s). The host reports "+
			"%s: migrate or remove them, or take the host out of maintenance mode in Morpheus, then apply again",
			hvmHostEvacuateTimeout, len(remaining), strings.Join(remaining, ", "), state)
	case errors.Is(err, errHVMMaintenancePending):
		return fmt.Errorf("Morpheus had not started the host's maintenance mode within %s (%s); check the appliance's job "+
			"queue and the host in Morpheus, then apply again", hvmHostEvacuateTimeout, state)
	case errors.Is(err, errHVMMaintenanceUnrecorded):
		return fmt.Errorf("the host is empty but Morpheus had not recorded it in maintenance within %s (%s); "+
			"check the host in Morpheus, then apply again", hvmHostEvacuateTimeout, state)
	case err != nil:
		return fmt.Errorf("while waiting for the host to empty (%s): %w", state, err)
	}

	tflog.Info(ctx, "HVM host evacuated", map[string]any{"host": host.name, "server": host.id})

	return nil
}

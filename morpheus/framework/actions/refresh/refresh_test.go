// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package refresh_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/actions/refresh"
	"github.com/HPE/terraform-provider-hpe/morpheus/model"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/clientfactory"
)

func TestUnitSettingsDefaultToWaitingTenMinutes(t *testing.T) {
	t.Parallel()

	wait, timeout, diags := refresh.Settings(types.BoolNull(), types.StringNull())
	if diags.HasError() || !wait || timeout != refresh.DefaultTimeout {
		t.Fatalf("Settings(null, null) = %v, %s, %v", wait, timeout, diags)
	}

	wait, timeout, diags = refresh.Settings(types.BoolValue(false), types.StringValue("90s"))
	if diags.HasError() || wait || timeout != 90*time.Second {
		t.Fatalf("Settings(false, 90s) = %v, %s, %v", wait, timeout, diags)
	}

	for _, bad := range []string{"soon", "0s", "-1m", "10"} {
		if _, _, diags := refresh.Settings(types.BoolNull(), types.StringValue(bad)); !diags.HasError() {
			t.Errorf("Settings(timeout=%q): want an error", bad)
		}
	}
}

// The wait ends with the first probe recorded after the refresh that is not
// syncing: a status date or a sync time later than the earlier probe's.
func TestUnitWaitEndsOnAStatusRecordedAfterTheRefresh(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 11, 19, 11, 0, 0, 0, time.UTC)
	before := refresh.Probe{Status: "ok", StatusDate: t0, LastSync: t0}

	probes := []refresh.Probe{
		{Status: "ok", StatusDate: t0, LastSync: t0},                                           // not started
		{Status: "syncing", StatusDate: t0.Add(time.Second)},                                   // started
		{Status: "ok", StatusDate: t0.Add(3 * time.Second), LastSync: t0.Add(3 * time.Second)}, // done
		{Status: "ok", StatusDate: t0.Add(9 * time.Second)},                                    // never reached
	}

	var calls int
	var progress []string

	got, err := refresh.Wait(context.Background(), "the thing", before, time.Minute, time.Millisecond,
		func(context.Context) (refresh.Probe, error) {
			p := probes[calls]
			calls++

			return p, nil
		},
		func(msg string) { progress = append(progress, msg) },
	)
	if err != nil {
		t.Fatal(err)
	}

	if calls != 3 || !got.StatusDate.Equal(t0.Add(3*time.Second)) {
		t.Errorf("Wait took %d probes and returned %+v; want 3 probes ending on the third", calls, got)
	}

	if len(progress) == 0 || !strings.Contains(progress[len(progress)-1], "sync finished") {
		t.Errorf("progress = %q; want it to end with the sync finished", progress)
	}
}

// An error status recorded after the refresh fails the wait with the
// appliance's message; a probe that errors fails it at once; a timeout
// fails it with the last status.
func TestUnitWaitFailures(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 11, 19, 11, 0, 0, 0, time.UTC)
	before := refresh.Probe{Status: "ok", StatusDate: t0}
	quiet := func(string) {}

	_, err := refresh.Wait(context.Background(), "the thing", before, time.Minute, time.Millisecond,
		func(context.Context) (refresh.Probe, error) {
			return refresh.Probe{Status: "error", StatusMessage: "repository unreachable", StatusDate: t0.Add(time.Second)}, nil
		}, quiet)
	if err == nil || !strings.Contains(err.Error(), "repository unreachable") {
		t.Errorf("Wait with an error status: %v", err)
	}

	_, err = refresh.Wait(context.Background(), "the thing", before, time.Minute, time.Millisecond,
		func(context.Context) (refresh.Probe, error) { return refresh.Probe{}, errors.New("boom") }, quiet)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("Wait with a failing probe: %v", err)
	}

	_, err = refresh.Wait(context.Background(), "the thing", before, 20*time.Millisecond, time.Millisecond,
		func(context.Context) (refresh.Probe, error) { return before, nil }, quiet)
	if err == nil || !strings.Contains(err.Error(), "did not finish within") {
		t.Errorf("Wait past the timeout: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = refresh.Wait(ctx, "the thing", before, time.Minute, time.Millisecond,
		func(context.Context) (refresh.Probe, error) { return before, nil }, quiet)
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Errorf("Wait with a cancelled context: %v", err)
	}
}

// GetJSON reads through the SDK client's transport with its headers, and
// reports the appliance's message on a failure.
func TestUnitGetJSONUsesTheClientAndReportsFailures(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer unit-test" {
			w.WriteHeader(http.StatusUnauthorized)

			return
		}

		switch r.URL.Path {
		case "/api/integrations/6":
			_, _ = w.Write([]byte(`{"integration":{"name":"repo","status":"ok"},"success":true}`))
		case "/api/integrations/7":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"msg":"Integration not found with id 7"}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	cf := clientfactory.New(model.MorpheusProviderModel{
		URL:         types.StringValue(srv.URL),
		AccessToken: types.StringValue("unit-test"),
	})

	client, err := cf.NewClient(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	var got struct {
		Integration struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"integration"`
	}

	if err := refresh.GetJSON(context.Background(), client, "/api/integrations/6", &got); err != nil {
		t.Fatal(err)
	}

	if got.Integration.Name != "repo" || got.Integration.Status != "ok" {
		t.Errorf("GetJSON decoded %+v", got)
	}

	err = refresh.GetJSON(context.Background(), client, "/api/integrations/7", &got)
	if err == nil || !strings.Contains(err.Error(), "Integration not found with id 7") || !strings.Contains(err.Error(), "404") {
		t.Errorf("GetJSON of a missing integration: %v", err)
	}
}

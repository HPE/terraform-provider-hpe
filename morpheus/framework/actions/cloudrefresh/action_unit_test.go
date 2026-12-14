// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package cloudrefresh_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/actions/cloudrefresh"
	"github.com/HPE/terraform-provider-hpe/morpheus/model"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/clientfactory"
)

// fakeAppliance serves one cloud whose refresh takes a poll to report: the
// probe after the refresh sees a later lastSync.
type fakeAppliance struct {
	mu        sync.Mutex
	refreshes []map[string]any
	polls     int
	lastSync  time.Time
}

func (f *fakeAppliance) handler(t *testing.T) http.Handler {
	t.Helper()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/zones/1/refresh":
			body := map[string]any{}
			raw, _ := io.ReadAll(r.Body)
			if len(raw) > 0 {
				_ = json.Unmarshal(raw, &body)
			}
			f.refreshes = append(f.refreshes, body)
			_, _ = w.Write([]byte(`{"success":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/zones/1":
			if len(f.refreshes) > 0 {
				f.polls++
				if f.polls >= 2 {
					f.lastSync = f.lastSync.Add(time.Second)
				}
			}

			_ = json.NewEncoder(w).Encode(map[string]any{"zone": map[string]any{
				"id": 1, "name": "Example Cloud", "status": "ok",
				"statusDate": f.lastSync.Format(time.RFC3339Nano), "lastSync": f.lastSync.Format(time.RFC3339Nano),
			}})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
}

func configured(t *testing.T, srv *httptest.Server) action.Action {
	t.Helper()

	a := cloudrefresh.NewAction()
	cf := clientfactory.New(model.MorpheusProviderModel{
		URL:         types.StringValue(srv.URL),
		AccessToken: types.StringValue("unit-test"),
	})

	resp := &action.ConfigureResponse{}
	a.(action.ActionWithConfigure).Configure(context.Background(), action.ConfigureRequest{ProviderData: cf}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}

	return a
}

func config(t *testing.T, a action.Action, values map[string]tftypes.Value) tfsdk.Config {
	t.Helper()

	schemaResp := &action.SchemaResponse{}
	a.Schema(context.Background(), action.SchemaRequest{}, schemaResp)

	objType := schemaResp.Schema.Type().TerraformType(context.Background())

	all := map[string]tftypes.Value{
		"cloud_id": tftypes.NewValue(tftypes.Number, 1),
		"mode":     tftypes.NewValue(tftypes.String, nil),
		"period":   tftypes.NewValue(tftypes.String, nil),
		"rebuild":  tftypes.NewValue(tftypes.Bool, nil),
		"wait":     tftypes.NewValue(tftypes.Bool, nil),
		"timeout":  tftypes.NewValue(tftypes.String, nil),
	}
	for k, v := range values {
		all[k] = v
	}

	return tfsdk.Config{Schema: schemaResp.Schema, Raw: tftypes.NewValue(objType, all)}
}

func invoke(t *testing.T, a action.Action, cfg tfsdk.Config) (*action.InvokeResponse, []string) {
	t.Helper()

	var progress []string
	resp := &action.InvokeResponse{SendProgress: func(e action.InvokeProgressEvent) { progress = append(progress, e.Message) }}
	a.Invoke(context.Background(), action.InvokeRequest{Config: cfg}, resp)

	return resp, progress
}

func TestUnitInvokeRefreshesAndWaitsForTheSync(t *testing.T) {
	cloudrefresh.PollInterval = time.Millisecond

	f := &fakeAppliance{lastSync: time.Date(2026, 11, 19, 11, 0, 0, 0, time.UTC)}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()

	a := configured(t, srv)
	resp, progress := invoke(t, a, config(t, a, nil))
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}

	if len(f.refreshes) != 1 || len(f.refreshes[0]) != 0 {
		t.Errorf("appliance saw refreshes %v; want one with an empty body (the standard refresh)", f.refreshes)
	}

	if f.polls < 2 {
		t.Errorf("appliance saw %d polls after the refresh; want at least 2", f.polls)
	}

	joined := strings.Join(progress, "\n")
	for _, want := range []string{"cloud 1 (Example Cloud): refresh queued, waiting for the sync", "sync finished"} {
		if !strings.Contains(joined, want) {
			t.Errorf("progress %q: missing %q", joined, want)
		}
	}
}

// A mode other than the standard refresh queues the job and does not wait,
// and sends the costing settings.
func TestUnitInvokeWithAModeQueuesOnly(t *testing.T) {
	f := &fakeAppliance{lastSync: time.Date(2026, 11, 19, 11, 0, 0, 0, time.UTC)}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()

	a := configured(t, srv)
	resp, progress := invoke(t, a, config(t, a, map[string]tftypes.Value{
		"mode":    tftypes.NewValue(tftypes.String, "costing"),
		"period":  tftypes.NewValue(tftypes.String, "202510"),
		"rebuild": tftypes.NewValue(tftypes.Bool, true),
	}))
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}

	if len(f.refreshes) != 1 {
		t.Fatalf("appliance saw refreshes %v; want one", f.refreshes)
	}

	body := f.refreshes[0]
	if body["mode"] != "costing" || body["period"] != "202510" || body["rebuild"] != "true" {
		t.Errorf("refresh body = %v; want mode costing, period 202510, rebuild \"true\"", body)
	}

	if f.polls != 0 {
		t.Errorf("appliance saw %d polls; want none for a costing refresh", f.polls)
	}

	if len(progress) != 1 || !strings.HasSuffix(progress[0], "costing refresh queued") {
		t.Errorf("progress = %q; want the one 'costing refresh queued'", progress)
	}
}

func TestUnitValidateConfigTiesPeriodAndRebuildToCosting(t *testing.T) {
	a := cloudrefresh.NewAction()

	validate := func(values map[string]tftypes.Value) *action.ValidateConfigResponse {
		resp := &action.ValidateConfigResponse{}
		a.(action.ActionWithValidateConfig).ValidateConfig(context.Background(),
			action.ValidateConfigRequest{Config: config(t, a, values)}, resp)

		return resp
	}

	if resp := validate(map[string]tftypes.Value{"period": tftypes.NewValue(tftypes.String, "202510")}); !resp.Diagnostics.HasError() {
		t.Error("period without mode = costing: want an error")
	}

	if resp := validate(map[string]tftypes.Value{
		"mode": tftypes.NewValue(tftypes.String, "daily"), "rebuild": tftypes.NewValue(tftypes.Bool, true),
	}); !resp.Diagnostics.HasError() {
		t.Error("rebuild with mode = daily: want an error")
	}

	if resp := validate(map[string]tftypes.Value{
		"mode": tftypes.NewValue(tftypes.String, "costing"), "period": tftypes.NewValue(tftypes.String, "202510"),
	}); resp.Diagnostics.HasError() {
		t.Errorf("period with mode = costing: %v", resp.Diagnostics)
	}

	if resp := validate(map[string]tftypes.Value{"timeout": tftypes.NewValue(tftypes.String, "soon")}); !resp.Diagnostics.HasError() {
		t.Error("timeout = soon: want an error")
	}
}

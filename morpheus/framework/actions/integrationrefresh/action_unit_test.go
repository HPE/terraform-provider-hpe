// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package integrationrefresh_test

import (
	"context"
	"encoding/json"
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

	"github.com/HPE/terraform-provider-hpe/morpheus/framework/actions/integrationrefresh"
	"github.com/HPE/terraform-provider-hpe/morpheus/model"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/clientfactory"
)

// fakeAppliance serves one integration whose refresh takes a few polls to
// report, as the real one does: the refresh queues a sync, the next probe
// sees it syncing, the one after sees it done with a later status date.
type fakeAppliance struct {
	mu        sync.Mutex
	refreshes int
	polls     int
	status    string
	date      time.Time
	finalErr  bool
}

func (f *fakeAppliance) handler(t *testing.T) http.Handler {
	t.Helper()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		// The generated client decodes a body by its content type.
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/integrations/6/refresh":
			f.refreshes++
			f.polls = 0
			_, _ = w.Write([]byte(`{"success":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/integrations/6":
			if f.refreshes > 0 {
				f.polls++
				switch {
				case f.polls == 1:
					f.status = "syncing"
					f.date = f.date.Add(time.Second)
				case f.polls >= 2 && f.finalErr:
					f.status = "error"
					f.date = f.date.Add(time.Second)
				case f.polls >= 2:
					f.status = "ok"
					f.date = f.date.Add(time.Second)
				}
			}

			body := map[string]any{"integration": map[string]any{
				"id": 6, "name": "repo", "status": f.status, "statusDate": f.date.Format(time.RFC3339Nano),
				"statusMessage": map[bool]any{true: "repository unreachable", false: nil}[f.status == "error"],
			}}
			_ = json.NewEncoder(w).Encode(body)
		case r.Method == http.MethodGet && r.URL.Path == "/api/integrations/7":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"msg":"Integration not found with id 7"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
}

func configured(t *testing.T, srv *httptest.Server) action.Action {
	t.Helper()

	a := integrationrefresh.NewAction()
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

func config(t *testing.T, a action.Action, id int64, wait, timeout tftypes.Value) tfsdk.Config {
	t.Helper()

	schemaResp := &action.SchemaResponse{}
	a.Schema(context.Background(), action.SchemaRequest{}, schemaResp)

	objType := schemaResp.Schema.Type().TerraformType(context.Background())

	return tfsdk.Config{
		Schema: schemaResp.Schema,
		Raw: tftypes.NewValue(objType, map[string]tftypes.Value{
			"integration_id": tftypes.NewValue(tftypes.Number, id),
			"wait":           wait,
			"timeout":        timeout,
		}),
	}
}

func invoke(t *testing.T, a action.Action, cfg tfsdk.Config) (*action.InvokeResponse, []string) {
	t.Helper()

	var progress []string
	resp := &action.InvokeResponse{SendProgress: func(e action.InvokeProgressEvent) { progress = append(progress, e.Message) }}
	a.Invoke(context.Background(), action.InvokeRequest{Config: cfg}, resp)

	return resp, progress
}

func TestUnitInvokeRefreshesAndWaitsForTheSync(t *testing.T) {
	integrationrefresh.PollInterval = time.Millisecond

	f := &fakeAppliance{status: "ok", date: time.Date(2026, 11, 19, 11, 0, 0, 0, time.UTC)}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()

	a := configured(t, srv)
	resp, progress := invoke(t, a, config(t, a, 6,
		tftypes.NewValue(tftypes.Bool, nil), tftypes.NewValue(tftypes.String, "30s")))
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}

	if f.refreshes != 1 || f.polls < 2 {
		t.Errorf("appliance saw %d refreshes and %d polls after it; want 1 and at least 2", f.refreshes, f.polls)
	}

	joined := strings.Join(progress, "\n")
	for _, want := range []string{"integration 6 (repo): refresh queued, waiting for the sync", "sync finished"} {
		if !strings.Contains(joined, want) {
			t.Errorf("progress %q: missing %q", joined, want)
		}
	}
}

func TestUnitInvokeWithoutWaitingQueuesOnly(t *testing.T) {
	f := &fakeAppliance{status: "ok", date: time.Date(2026, 11, 19, 11, 0, 0, 0, time.UTC)}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()

	a := configured(t, srv)
	resp, progress := invoke(t, a, config(t, a, 6,
		tftypes.NewValue(tftypes.Bool, false), tftypes.NewValue(tftypes.String, nil)))
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}

	if f.refreshes != 1 || f.polls != 0 {
		t.Errorf("appliance saw %d refreshes and %d polls after it; want 1 and none", f.refreshes, f.polls)
	}

	if len(progress) != 1 || !strings.HasSuffix(progress[0], "refresh queued") {
		t.Errorf("progress = %q; want the one 'refresh queued'", progress)
	}
}

func TestUnitInvokeReportsASyncError(t *testing.T) {
	integrationrefresh.PollInterval = time.Millisecond

	f := &fakeAppliance{status: "ok", date: time.Date(2026, 11, 19, 11, 0, 0, 0, time.UTC), finalErr: true}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()

	a := configured(t, srv)
	resp, _ := invoke(t, a, config(t, a, 6,
		tftypes.NewValue(tftypes.Bool, nil), tftypes.NewValue(tftypes.String, nil)))
	if !resp.Diagnostics.HasError() {
		t.Fatal("want an error for a sync that finished with status error")
	}

	if detail := resp.Diagnostics.Errors()[0].Detail(); !strings.Contains(detail, "repository unreachable") {
		t.Errorf("error detail %q: want the appliance's status message", detail)
	}
}

func TestUnitInvokeOfAMissingIntegrationFailsBeforeRefreshing(t *testing.T) {
	f := &fakeAppliance{status: "ok", date: time.Date(2026, 11, 19, 11, 0, 0, 0, time.UTC)}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()

	a := configured(t, srv)
	resp, _ := invoke(t, a, config(t, a, 7,
		tftypes.NewValue(tftypes.Bool, nil), tftypes.NewValue(tftypes.String, nil)))
	if !resp.Diagnostics.HasError() {
		t.Fatal("want an error for a missing integration")
	}

	if detail := resp.Diagnostics.Errors()[0].Detail(); !strings.Contains(detail, "Integration not found with id 7") {
		t.Errorf("error detail %q: want the appliance's message", detail)
	}

	if f.refreshes != 0 {
		t.Errorf("appliance saw %d refreshes; want none for a missing integration", f.refreshes)
	}
}

func TestUnitValidateConfigRejectsABadTimeout(t *testing.T) {
	a := integrationrefresh.NewAction()
	cfg := config(t, a, 6, tftypes.NewValue(tftypes.Bool, nil), tftypes.NewValue(tftypes.String, "soon"))

	resp := &action.ValidateConfigResponse{}
	a.(action.ActionWithValidateConfig).ValidateConfig(context.Background(), action.ValidateConfigRequest{Config: cfg}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("want an error for timeout = \"soon\"")
	}
}

// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package user

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

// enabled has no schema default. With one, a user that is disabled on the
// appliance -- disabled in the UI, or imported that way -- was planned back
// to enabled by any configuration that did not mention the attribute, and the
// next apply re-enabled the account. It keeps the appliance's value instead.
func TestUnitEnabledHasNoDefault(t *testing.T) {
	t.Parallel()

	attr, ok := UserResourceSchema(context.Background()).Attributes["enabled"].(schema.BoolAttribute)
	if !ok {
		t.Fatal("enabled is not a bool attribute")
	}

	if attr.Default != nil {
		t.Error("enabled has a default: a configuration that does not set it would re-enable a disabled user")
	}

	if !attr.Optional || !attr.Computed {
		t.Errorf("enabled: optional=%v computed=%v, want both", attr.Optional, attr.Computed)
	}

	if len(attr.PlanModifiers) == 0 {
		t.Error("enabled has no plan modifier: unset, it would be unknown on every plan instead of keeping the state")
	}
}

// disablesUser: only a planned false over a user that is not already disabled.
func TestUnitDisablesUser(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		plan, state types.Bool
		want        bool
	}{
		{name: "enabled to disabled", plan: types.BoolValue(false), state: types.BoolValue(true), want: true},
		{name: "already disabled", plan: types.BoolValue(false), state: types.BoolValue(false)},
		{name: "disabled to enabled", plan: types.BoolValue(true), state: types.BoolValue(false)},
		{name: "stays enabled", plan: types.BoolValue(true), state: types.BoolValue(true)},
		{name: "not known yet", plan: types.BoolUnknown(), state: types.BoolValue(true)},
		{name: "not set", plan: types.BoolNull(), state: types.BoolValue(true)},
		{name: "state from before the attribute existed", plan: types.BoolValue(false), state: types.BoolNull(), want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := disablesUser(UserModel{Enabled: tc.plan}, UserModel{Enabled: tc.state}); got != tc.want {
				t.Errorf("disablesUser = %v, want %v", got, tc.want)
			}
		})
	}
}

// refuseDisablingSelf: an error when the user being disabled is the one the
// provider is signed in as, nothing for another user, and a warning (not an
// error) when the signed-in user cannot be determined.
func TestUnitRefuseDisablingSelf(t *testing.T) {
	t.Parallel()

	serve := func(body string, status int) *sdk.APIClient {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/whoami" {
				t.Errorf("unexpected path %s", r.URL.Path)
			}

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)

		cfg := sdk.NewConfiguration()
		cfg.Servers = sdk.ServerConfigurations{{URL: srv.URL}}

		return sdk.NewAPIClient(cfg)
	}

	ctx := context.Background()
	me := `{"user":{"id":7,"username":"admin"}}`

	d := refuseDisablingSelf(ctx, serve(me, http.StatusOK), 7, "admin")
	if d.ErrorsCount() != 1 || !strings.Contains(d.Errors()[0].Summary(), "provider's own user") {
		t.Errorf("own user: want one error, got %v", d)
	}

	if d := refuseDisablingSelf(ctx, serve(me, http.StatusOK), 8, "someone"); len(d) != 0 {
		t.Errorf("another user: want no diagnostics, got %v", d)
	}

	for name, client := range map[string]*sdk.APIClient{
		"whoami fails":          serve(`{"success":false}`, http.StatusInternalServerError),
		"whoami names no user":  serve(`{}`, http.StatusOK),
		"whoami user has no id": serve(`{"user":{"username":"admin"}}`, http.StatusOK),
	} {
		d := refuseDisablingSelf(ctx, client, 7, "admin")
		if d.HasError() || d.WarningsCount() != 1 {
			t.Errorf("%s: want one warning and no error, got %v", name, d)
		}
	}
}

// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package taskscript

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

// checkRepositoryExists: a repository source whose id Morpheus knows passes;
// an unknown id is an error that lists the known repositories (or says there
// is none and to add the Git integration); a listing that cannot be read is a
// warning, not an error; other sources are not checked. MORPH-21045.
func TestUnitCheckRepositoryExists(t *testing.T) {
	t.Parallel()

	serve := func(body string, status int) *sdk.APIClient {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/options/codeRepositories" {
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
	two := `{"success":true,"data":[{"name":"infra (gitlab)","value":3},{"name":"apps (github)","value":9}]}`

	plan := func(sourceType string, repo int64) Flat {
		f := Flat{SourceType: types.StringValue(sourceType), RepositoryId: types.Int64Null()}
		if repo != 0 {
			f.RepositoryId = types.Int64Value(repo)
		}

		return f
	}

	if d := checkRepositoryExists(ctx, serve(two, 200), plan("repository", 9)); d.HasError() {
		t.Errorf("known repository: %v", d)
	}

	d := checkRepositoryExists(ctx, serve(two, 200), plan("repository", 42))
	if !d.HasError() || !strings.Contains(d.Errors()[0].Detail(), "3 infra (gitlab), 9 apps (github)") {
		t.Errorf("unknown repository: want an error listing the known ones, got %v", d)
	}

	d = checkRepositoryExists(ctx, serve(`{"success":true,"data":[]}`, 200), plan("repository", 42))
	if !d.HasError() || !strings.Contains(d.Errors()[0].Detail(), "add a Git integration") {
		t.Errorf("no repositories at all: want the add-an-integration hint, got %v", d)
	}

	// The listing itself cannot be read: a warning, and the apply goes on.
	d = checkRepositoryExists(ctx, serve(`{"success":false}`, 500), plan("repository", 42))
	if d.HasError() || d.WarningsCount() != 1 || !strings.Contains(d.Warnings()[0].Summary(), "Could not verify") {
		t.Errorf("listing failed: want one warning and no error, got %v", d)
	}

	d = checkRepositoryExists(ctx, serve(`{"success":false,"msg":"forbidden"}`, 403), plan("repository", 42))
	if d.HasError() || d.WarningsCount() != 1 {
		t.Errorf("listing forbidden: want one warning and no error, got %v", d)
	}

	// The known repositories are listed by id, numerically, not as text.
	unordered := `{"success":true,"data":[{"name":"ten","value":10},{"name":"three","value":3},{"name":"twenty","value":20}]}`

	d = checkRepositoryExists(ctx, serve(unordered, 200), plan("repository", 42))
	if !d.HasError() || !strings.Contains(d.Errors()[0].Detail(), "3 three, 10 ten, 20 twenty") {
		t.Errorf("unknown repository: want the known ones in id order, got %v", d)
	}

	// A long listing is cut off, with the count of what is left out.
	var many strings.Builder

	many.WriteString(`{"success":true,"data":[`)

	for i := 1; i <= knownRepositoriesShown+7; i++ {
		if i > 1 {
			many.WriteString(",")
		}

		many.WriteString(`{"name":"r","value":` + strconv.Itoa(i) + `}`)
	}

	many.WriteString(`]}`)

	d = checkRepositoryExists(ctx, serve(many.String(), 200), plan("repository", 4242))
	if !d.HasError() {
		t.Fatalf("unknown repository in a long listing: want an error, got %v", d)
	}

	detail := d.Errors()[0].Detail()
	if !strings.Contains(detail, "and 7 more") || strings.Contains(detail, strconv.Itoa(knownRepositoriesShown+1)+" r") {
		t.Errorf("long listing: want %d shown and 7 counted, got %q", knownRepositoriesShown, detail)
	}

	// Not a repository source: no call is made (the server would fail the test).
	if d := checkRepositoryExists(ctx, serve(`garbage`, 500), plan("url", 0)); d.HasError() {
		t.Errorf("url source: %v", d)
	}
}

// RepositorySourceValidator: a repository source without a repository_id is an
// error at plan time; a repository_id on another source type is a warning,
// since Morpheus ignores it and such configurations have always applied; and
// nothing is reported while either value is unknown.
func TestUnitRepositorySourceValidator(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	sch := schema.Schema{Attributes: map[string]schema.Attribute{
		"source_type":   schema.StringAttribute{Required: true},
		"repository_id": schema.Int64Attribute{Optional: true, Computed: true},
	}}
	objType := tftypes.Object{AttributeTypes: map[string]tftypes.Type{
		"source_type": tftypes.String, "repository_id": tftypes.Number,
	}}

	var (
		noRepo      = tftypes.NewValue(tftypes.Number, nil)
		unknownRepo = tftypes.NewValue(tftypes.Number, tftypes.UnknownValue)
		repo        = tftypes.NewValue(tftypes.Number, 9)
		source      = func(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }
		unknownSrc  = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	)

	cases := []struct {
		name         string
		source, repo tftypes.Value
		wantError    string
		wantWarning  string
	}{
		{name: "repository with an id", source: source("repository"), repo: repo},
		{name: "repository without an id", source: source("repository"), repo: noRepo, wantError: "Missing repository"},
		{name: "local without an id", source: source("local"), repo: noRepo},
		{name: "local with an id", source: source("local"), repo: repo, wantWarning: "repository_id has no effect"},
		{name: "url with an id", source: source("url"), repo: repo, wantWarning: "repository_id has no effect"},
		{name: "repository, id not known yet", source: source("repository"), repo: unknownRepo},
		{name: "source not known yet, with an id", source: unknownSrc, repo: repo},
		{name: "source not known yet, no id", source: unknownSrc, repo: noRepo},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req := resource.ValidateConfigRequest{Config: tfsdk.Config{
				Schema: sch,
				Raw: tftypes.NewValue(objType, map[string]tftypes.Value{
					"source_type": tc.source, "repository_id": tc.repo,
				}),
			}}
			resp := &resource.ValidateConfigResponse{}

			RepositorySourceValidator{}.ValidateResource(ctx, req, resp)

			switch {
			case tc.wantError != "":
				if resp.Diagnostics.ErrorsCount() != 1 || resp.Diagnostics.Errors()[0].Summary() != tc.wantError {
					t.Fatalf("got %v, want the error %q", resp.Diagnostics, tc.wantError)
				}
			case tc.wantWarning != "":
				if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 1 ||
					resp.Diagnostics.Warnings()[0].Summary() != tc.wantWarning {
					t.Fatalf("got %v, want only the warning %q", resp.Diagnostics, tc.wantWarning)
				}

				if !strings.Contains(resp.Diagnostics.Warnings()[0].Detail(), "ignores it") {
					t.Errorf("warning does not say Morpheus ignores the id: %q", resp.Diagnostics.Warnings()[0].Detail())
				}
			default:
				if len(resp.Diagnostics) != 0 {
					t.Fatalf("got %v, want no diagnostics", resp.Diagnostics)
				}
			}
		})
	}
}

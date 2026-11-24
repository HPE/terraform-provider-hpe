// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package configure

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/clientfactory"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/constants"
)

// ActionWithMorpheusConfigure gives an action the Morpheus client factory the
// provider was configured with, as ResourceWithMorpheusConfigure does for a
// resource. Embed it and call NewClient from Invoke.
type ActionWithMorpheusConfigure struct {
	cf         clientfactory.ClientFactory
	configured bool
}

func (a *ActionWithMorpheusConfigure) Configure(
	ctx context.Context,
	req action.ConfigureRequest,
	resp *action.ConfigureResponse,
) {
	// provider.Configure is not guaranteed to have run yet
	if req.ProviderData == nil {
		return
	}

	cf, ok := req.ProviderData.(*clientfactory.ClientFactory)
	if !ok {
		tflog.Debug(ctx, "Nil ProviderData sub block")
		msg := `
Morpheus action present, but possible missing morpheus provider block.
provider "hpe" {
  morpheus { <- missing or duplicate?
    url = "https://example.com"
  }
}`
		resp.Diagnostics.AddError(
			constants.ProviderName+" client creation failed",
			msg,
		)

		return
	}

	a.cf = *cf
	a.configured = true
}

func (a *ActionWithMorpheusConfigure) NewClient(
	ctx context.Context,
) (*sdk.APIClient, error) {
	return a.cf.NewClient(ctx)
}

// Configured reports whether Configure has run with provider data.
func (a *ActionWithMorpheusConfigure) Configured() bool {
	return a.configured
}

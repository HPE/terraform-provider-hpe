// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package taskscript

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/utils/errfmt"
)

// sourceTypeRepository is the source_type that reads the script from a Git
// repository Morpheus knows through a Git integration.
const sourceTypeRepository = "repository"

// knownRepositoriesShown is the most repositories an "unknown repository"
// error lists; a tenant with a large Git integration has hundreds.
const knownRepositoriesShown = 20

// RepositorySourceValidator is a resource config validator for the script
// task resources: a repository source needs a repository_id. Morpheus does
// not check it -- it saves the task with no repository and fails later with a
// bare 500 ("Looks like the server threw a gasket"). MORPH-21045.
//
// A repository_id on another source type is reported as a warning, not an
// error: Morpheus ignores it there, so configurations that carry one have
// always applied, and refusing them now would break them for no gain.
type RepositorySourceValidator struct{}

func (v RepositorySourceValidator) Description(context.Context) string {
	return "source_type = \"repository\" requires repository_id; on the other source types it is ignored"
}

func (v RepositorySourceValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v RepositorySourceValidator) ValidateResource(
	ctx context.Context,
	req resource.ValidateConfigRequest,
	resp *resource.ValidateConfigResponse,
) {
	var sourceType types.String

	var repositoryID types.Int64

	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("source_type"), &sourceType)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("repository_id"), &repositoryID)...)

	if resp.Diagnostics.HasError() || sourceType.IsUnknown() || repositoryID.IsUnknown() {
		return
	}

	isRepository := sourceType.ValueString() == sourceTypeRepository
	hasRepository := !repositoryID.IsNull()

	switch {
	case isRepository && !hasRepository:
		resp.Diagnostics.AddAttributeError(
			path.Root("repository_id"),
			"Missing repository",
			"source_type = \"repository\" reads the script from a Git repository, so repository_id is required: "+
				"the id of a repository of a Git integration (Administration > Integrations), as listed by "+
				"GET /api/options/codeRepositories.",
		)
	case !isRepository && hasRepository && !sourceType.IsNull():
		resp.Diagnostics.AddAttributeWarning(
			path.Root("repository_id"),
			"repository_id has no effect",
			fmt.Sprintf("repository_id applies to source_type = \"repository\" only; this task's source_type is %q, "+
				"so Morpheus ignores it. Remove repository_id, or set source_type = \"repository\" to read the "+
				"script from the repository.", sourceType.ValueString()),
		)
	}
}

// checkRepositoryExists confirms, before a create or update with a repository
// source, that Morpheus knows the repository: an unknown id is saved as "no
// repository" and the task then fails with a 500 that names nothing. The
// repositories Morpheus knows are listed in the error so the right id can be
// picked, or the Git integration added first.
//
// Only a confirmed unknown id is an error. When the listing itself cannot be
// read -- a role without access to the option sources, say -- the check is
// skipped with a warning: the id may well be right, and refusing the apply
// would block a task the appliance would have accepted.
func checkRepositoryExists(ctx context.Context, client *sdk.APIClient, plan Flat) diag.Diagnostics {
	var diags diag.Diagnostics

	if plan.SourceType.ValueString() != sourceTypeRepository ||
		plan.RepositoryId.IsNull() || plan.RepositoryId.IsUnknown() {
		return diags
	}

	want := plan.RepositoryId.ValueInt64()

	list, hresp, err := client.OptionsAPI.ListCodeRepositories(ctx).Execute()
	if err := errfmt.CheckResponse(err, hresp); err != nil {
		diags.AddAttributeWarning(
			path.Root("repository_id"),
			"Could not verify the script repository",
			fmt.Sprintf("repository_id %d was not checked: listing the Git repositories Morpheus knows "+
				"(GET /api/options/codeRepositories) failed: %s. The task is sent as configured; if Morpheus does not "+
				"know the repository it saves the task without one, and the task then fails with a 500.", want, err.Error()),
		)

		return diags
	}

	type repository struct {
		id   int64
		name string
	}

	var known []repository

	if list != nil {
		for _, r := range list.Data {
			if r.Value == nil {
				continue
			}

			if *r.Value == want {
				return diags
			}

			name := ""
			if r.Name != nil {
				name = *r.Name
			}

			known = append(known, repository{id: *r.Value, name: name})
		}
	}

	sort.Slice(known, func(i, j int) bool { return known[i].id < known[j].id })

	shown := make([]string, 0, min(len(known), knownRepositoriesShown))
	for _, r := range known[:min(len(known), knownRepositoriesShown)] {
		shown = append(shown, strings.TrimSpace(fmt.Sprintf("%d %s", r.id, r.name)))
	}

	detail := fmt.Sprintf("repository_id %d is not a Git repository Morpheus knows, so the task cannot read its script "+
		"from it (Morpheus would save the task without a repository and fail with a 500). ", want)
	if len(known) == 0 {
		detail += "No Git repository is available: add a Git integration (Administration > Integrations) first, " +
			"then use the id of one of its repositories."
	} else {
		detail += "Use one of the repositories Morpheus knows: " + strings.Join(shown, ", ")
		if more := len(known) - len(shown); more > 0 {
			detail += fmt.Sprintf(" and %d more (GET /api/options/codeRepositories lists them all)", more)
		}

		detail += "; or add the Git integration that holds the one you meant."
	}

	diags.AddAttributeError(path.Root("repository_id"), "Unknown script repository", detail)

	return diags
}

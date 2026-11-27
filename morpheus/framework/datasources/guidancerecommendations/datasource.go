// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

// Package guidancerecommendations reads the appliance's guidance
// recommendations (Operations > Guidance): the savings and utilisation
// findings the guidance settings produce.
//
// The schema is written by hand, as the option_source_values data source's
// is: the listing's items are an anyOf of type-specific shapes in the API
// specification, which the schema generator does not map, and only the
// fields every recommendation shares are exposed here.
package guidancerecommendations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
	"github.com/HPE/terraform-provider-hpe/morpheus/configure"
)

const (
	summary = "read guidance recommendations data source"

	// pageSize is the listing page size; every page is read.
	pageSize = 100
	// maxPages bounds the requests made for a listing whose appliance reports
	// no total, so one that never serves an empty page cannot loop forever. A
	// reported total bounds the walk instead, however many pages it takes.
	maxPages = 200
	// maxBody bounds a response body.
	maxBody = 64 << 20
)

var _ datasource.DataSource = &DataSource{}

// NewDataSource returns the guidance recommendations data source.
func NewDataSource() datasource.DataSource {
	return &DataSource{}
}

// DataSource lists guidance recommendations.
type DataSource struct {
	configure.DataSourceWithMorpheusConfigure
	datasource.DataSource
}

// Model is the data source's state.
type Model struct {
	Type            types.String `tfsdk:"type"`
	Severity        types.String `tfsdk:"severity"`
	State           types.String `tfsdk:"state"`
	CloudId         types.Int64  `tfsdk:"cloud_id"`
	Recommendations types.List   `tfsdk:"recommendations"`
}

// Metadata returns the data source type name.
func (d *DataSource) Metadata(
	_ context.Context,
	req datasource.MetadataRequest,
	resp *datasource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_guidance_recommendations"
}

// Schema defines the schema for the data source.
func (d *DataSource) Schema(
	_ context.Context,
	_ datasource.SchemaRequest,
	resp *datasource.SchemaResponse,
) {
	description := "Lists the appliance's guidance recommendations — the savings and utilisation findings " +
		"(shutdown, resize, host capacity and balancing, datastore capacity, reservations, orphaned " +
		"resources) produced under the thresholds `hpe_morpheus_setting_guidance` sets, from the " +
		"appliance's 30-day look-back. Open recommendations are listed unless `state` says otherwise. Every " +
		"page of the listing is read; the filters narrow it on the appliance, `cloud_id` after reading."

	resp.Schema = schema.Schema{
		Description:         description,
		MarkdownDescription: description,
		Attributes: map[string]schema.Attribute{
			"type": schema.StringAttribute{
				Optional: true,
				Description: "Only recommendations of this type, by the type's name as the appliance lists them: " +
					"`Shutdown`, `Sizing`, `Host Capacity`, `Host Balancing`, `Datastore Capacity`, " +
					"`Reservation Recommendation` or `Orphaned Resources`.",
				MarkdownDescription: "Only recommendations of this type, by the type's name as the appliance lists them: " +
					"`Shutdown`, `Sizing`, `Host Capacity`, `Host Balancing`, `Datastore Capacity`, " +
					"`Reservation Recommendation` or `Orphaned Resources`.",
				Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"severity": schema.StringAttribute{
				Optional:            true,
				Description:         "Only recommendations of this severity: `info`, `low`, `warning` or `critical`.",
				MarkdownDescription: "Only recommendations of this severity: `info`, `low`, `warning` or `critical`.",
				Validators: []validator.String{
					stringvalidator.OneOfCaseInsensitive("info", "low", "warning", "critical"),
				},
			},
			"state": schema.StringAttribute{
				Optional: true,
				Description: "Which recommendations to list. Not set, only the open ones: those not yet acted on, " +
					"ignored or resolved. `processed` lists the ones that were acted on, `ignored` the ones that " +
					"were ignored, and `any` all of them, open or not.",
				MarkdownDescription: "Which recommendations to list. Not set, only the open ones: those not yet acted on, " +
					"ignored or resolved. `processed` lists the ones that were acted on, `ignored` the ones that " +
					"were ignored, and `any` all of them, open or not.",
				Validators: []validator.String{stringvalidator.OneOf("any", "processed", "ignored")},
			},
			"cloud_id": schema.Int64Attribute{
				Optional:            true,
				Description:         "Only recommendations about resources in this cloud.",
				MarkdownDescription: "Only recommendations about resources in this cloud.",
			},
			"recommendations": schema.ListNestedAttribute{
				Computed:            true,
				Description:         "The recommendations, ordered by id.",
				MarkdownDescription: "The recommendations, ordered by id.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: recommendationAttributes(),
				},
			},
		},
	}
}

func recommendationAttributes() map[string]schema.Attribute {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, Description: desc, MarkdownDescription: desc}
	}
	i64 := func(desc string) schema.Int64Attribute {
		return schema.Int64Attribute{Computed: true, Description: desc, MarkdownDescription: desc}
	}

	return map[string]schema.Attribute{
		"id":        i64("The ID of the recommendation."),
		"type_code": str("The type's code: `shutdown`, `size`, `hostCapacity`, `hostBalancing`, `datastoreCapacity`, …"),
		"type_name": str("The type's name, as the `type` filter takes it."),
		"severity":  str("The severity: `info`, `low`, `warning` or `critical`."),
		"state":     str("The state of the recommendation."),
		"resolved": schema.BoolAttribute{
			Computed:            true,
			Description:         "Whether the recommendation has been acted on or ignored.",
			MarkdownDescription: "Whether the recommendation has been acted on or ignored.",
		},
		"action_category": str("The kind of action proposed."),
		"action_title":    str("The proposed action, in short."),
		"action_message":  str("The proposed action, explained."),
		"action_type":     str("The action's type."),
		"action_value":    str("The action's value, for example the plan proposed by a resize."),
		"action_plan_id":  i64("The ID of the service plan a resize proposes, when it does."),
		"status_message":  str("The appliance's status message for the recommendation."),
		"savings_amount": schema.Float64Attribute{
			Computed:            true,
			Description:         "The estimated saving, in `savings_currency`.",
			MarkdownDescription: "The estimated saving, in `savings_currency`.",
		},
		"savings_currency": str("The currency of `savings_amount`."),
		"resource_type":    str("The kind of resource the recommendation is about, for example `ComputeServer`."),
		"resource_id":      i64("The ID of the resource the recommendation is about."),
		"resource_name":    str("The name of the resource the recommendation is about."),
		"cloud_id":         i64("The ID of the cloud the resource is in."),
		"cloud_name":       str("The name of the cloud the resource is in."),
		"date_created":     str("When the recommendation was made."),
		"last_updated":     str("When the recommendation last changed."),
	}
}

// recommendationType is the Terraform object type of one recommendation.
func recommendationType() types.ObjectType {
	attrs := map[string]attr.Type{}
	for name, a := range recommendationAttributes() {
		attrs[name] = a.GetType()
	}

	return types.ObjectType{AttrTypes: attrs}
}

// discovery is the part of a recommendation every type shares. The listing's
// items are type-specific shapes in the API; only these fields are read.
type discovery struct {
	Id             int64    `json:"id"`
	DateCreated    *string  `json:"dateCreated"`
	LastUpdated    *string  `json:"lastUpdated"`
	ActionCategory *string  `json:"actionCategory"`
	ActionMessage  *string  `json:"actionMessage"`
	ActionTitle    *string  `json:"actionTitle"`
	ActionType     *string  `json:"actionType"`
	ActionValue    *string  `json:"actionValue"`
	ActionPlanId   *int64   `json:"actionPlanId"`
	StatusMessage  *string  `json:"statusMessage"`
	State          *string  `json:"state"`
	Severity       *string  `json:"severity"`
	Resolved       *bool    `json:"resolved"`
	RefType        *string  `json:"refType"`
	RefId          *int64   `json:"refId"`
	RefName        *string  `json:"refName"`
	Zone           *idName  `json:"zone"`
	Type           *typeRef `json:"type"`
	Savings        *savings `json:"savings"`
}

type idName struct {
	Id   *int64  `json:"id"`
	Name *string `json:"name"`
}

type typeRef struct {
	Id   *int64  `json:"id"`
	Name *string `json:"name"`
	Code *string `json:"code"`
}

type savings struct {
	Amount   *float64 `json:"amount"`
	Currency *string  `json:"currency"`
}

type page struct {
	Success     *bool       `json:"success"`
	Msg         string      `json:"msg"`
	Discoveries []discovery `json:"discoveries"`
	Meta        struct {
		Total *int64 `json:"total"`
	} `json:"meta"`
}

// Read lists the recommendations and maps them onto the model.
func (d *DataSource) Read(
	ctx context.Context,
	req datasource.ReadRequest,
	resp *datasource.ReadResponse,
) {
	var data Model

	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	apiClient, err := d.NewClient(ctx)
	if err != nil {
		resp.Diagnostics.AddError(summary, "could not create sdk client")

		return
	}

	items, err := list(ctx, apiClient, data)
	if err != nil {
		resp.Diagnostics.AddError(summary, err.Error())

		return
	}

	values := make([]attr.Value, 0, len(items))

	for i := range items {
		v, diags := toValue(&items[i])
		resp.Diagnostics.Append(diags...)

		values = append(values, v)
	}

	if resp.Diagnostics.HasError() {
		return
	}

	recs, diags := types.ListValue(recommendationType(), values)
	resp.Diagnostics.Append(diags...)
	data.Recommendations = recs

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// list reads every page of GET /api/guidance with the configured filters and
// applies the cloud filter. It uses the SDK client's transport and headers
// directly, as the option source lookups do, because the listing's items do
// not decode into a single generated model.
func list(ctx context.Context, client *sdk.APIClient, data Model) ([]discovery, error) {
	cfg := client.GetConfig()
	if cfg == nil || len(cfg.Servers) == 0 || cfg.HTTPClient == nil {
		return nil, errors.New("client has no server URL or HTTP client")
	}

	base := strings.TrimRight(cfg.Servers[0].URL, "/") + "/api/guidance"

	query := url.Values{}
	query.Set("max", strconv.Itoa(pageSize))
	// The appliance's own order is by saving, which most recommendations tie
	// on: paging over ties can skip or repeat rows, and the order can change
	// between reads. The id is unique, so the walk and the result are stable.
	query.Set("sort", "id")
	query.Set("direction", "asc")

	if !data.Type.IsNull() && !data.Type.IsUnknown() {
		query.Set("type", data.Type.ValueString())
	}

	if !data.Severity.IsNull() && !data.Severity.IsUnknown() {
		// The appliance stores severities in lower case and compares exactly.
		query.Set("severity", strings.ToLower(data.Severity.ValueString()))
	}

	if !data.State.IsNull() && !data.State.IsUnknown() {
		query.Set("state", data.State.ValueString())
	}

	var all []discovery

	seen := map[int64]struct{}{}

	// The offset advances by what each page returned, not by what was asked
	// for, so an appliance that serves fewer than max per request is still
	// read to the end. With a reported total the walk ends when it is
	// reached. Without one it ends only on an empty page: a short page could
	// be the last one or an appliance capping its pages, and stopping there
	// would silently drop whatever it had not yet sent. That costs one extra
	// request at the end of a listing.
	//
	// Each recommendation is kept once, by id. A community licence is served
	// the first page whatever offset is asked for, while reporting the full
	// total: without this the same page would be appended until the total was
	// reached. A page that brings nothing new ends the walk, and the listing
	// is then refused as incomplete rather than returned short.
	for requests := 1; ; requests++ {
		query.Set("offset", strconv.Itoa(len(all)))

		p, err := fetch(ctx, cfg, base+"?"+query.Encode())
		if err != nil {
			return nil, err
		}

		if len(p.Discoveries) == 0 {
			break
		}

		added := 0

		for _, item := range p.Discoveries {
			if _, dup := seen[item.Id]; dup {
				continue
			}

			seen[item.Id] = struct{}{}

			all = append(all, item)
			added++
		}

		if added == 0 {
			total := "an unknown number"
			if p.Meta.Total != nil {
				total = strconv.FormatInt(*p.Meta.Total, 10)
			}

			return nil, fmt.Errorf("GET /api/guidance: the appliance served the same page again at offset %d, so only "+
				"%d of %s recommendations could be read. A community licence is limited to the first page of "+
				"recommendations; narrow the listing with type, severity or state so that it fits in one page",
				len(all), len(all), total)
		}

		if p.Meta.Total != nil {
			if int64(len(all)) >= *p.Meta.Total {
				break
			}

			continue
		}

		// Without a total, an appliance that never serves an empty page would
		// be read forever, so the walk stops after maxPages requests and the
		// listing is refused rather than returned incomplete.
		if requests >= maxPages {
			return nil, fmt.Errorf("GET /api/guidance: the listing did not end after %d requests (%d recommendations) and "+
				"the appliance reports no total, so it cannot be read completely; narrow it with type, severity or state",
				maxPages, len(all))
		}
	}

	if data.CloudId.IsNull() || data.CloudId.IsUnknown() {
		return all, nil
	}

	want := data.CloudId.ValueInt64()
	kept := all[:0]

	for _, item := range all {
		if item.Zone != nil && item.Zone.Id != nil && *item.Zone.Id == want {
			kept = append(kept, item)
		}
	}

	return kept, nil
}

func fetch(ctx context.Context, cfg *sdk.Configuration, full string) (*page, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, full, nil)
	if err != nil {
		return nil, fmt.Errorf("building request: %w", err)
	}

	httpReq.Header.Set("Accept", "application/json")

	for k, v := range cfg.DefaultHeader {
		httpReq.Header.Set(k, v)
	}

	resp, err := cfg.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("GET /api/guidance: %w", err)
	}

	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}

	var p page
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("GET /api/guidance returned %d and a body that is not the expected JSON: %s",
			resp.StatusCode, excerpt(body))
	}

	if resp.StatusCode != http.StatusOK || (p.Success != nil && !*p.Success) {
		msg := p.Msg
		if msg == "" {
			msg = excerpt(body)
		}

		return nil, fmt.Errorf("GET /api/guidance failed (%d): %s", resp.StatusCode, msg)
	}

	return &p, nil
}

func excerpt(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) > 200 {
		return s[:200] + "…"
	}

	return s
}

func toValue(d *discovery) (attr.Value, diag.Diagnostics) {
	str := func(s *string) attr.Value { return types.StringPointerValue(s) }
	i64 := func(i *int64) attr.Value { return types.Int64PointerValue(i) }

	vals := map[string]attr.Value{
		"id":               types.Int64Value(d.Id),
		"type_code":        types.StringNull(),
		"type_name":        types.StringNull(),
		"severity":         str(d.Severity),
		"state":            str(d.State),
		"resolved":         types.BoolPointerValue(d.Resolved),
		"action_category":  str(d.ActionCategory),
		"action_title":     str(d.ActionTitle),
		"action_message":   str(d.ActionMessage),
		"action_type":      str(d.ActionType),
		"action_value":     str(d.ActionValue),
		"action_plan_id":   i64(d.ActionPlanId),
		"status_message":   str(d.StatusMessage),
		"savings_amount":   types.Float64Null(),
		"savings_currency": types.StringNull(),
		"resource_type":    str(d.RefType),
		"resource_id":      i64(d.RefId),
		"resource_name":    str(d.RefName),
		"cloud_id":         types.Int64Null(),
		"cloud_name":       types.StringNull(),
		"date_created":     str(d.DateCreated),
		"last_updated":     str(d.LastUpdated),
	}

	if d.Type != nil {
		vals["type_code"] = str(d.Type.Code)
		vals["type_name"] = str(d.Type.Name)
	}

	if d.Savings != nil {
		vals["savings_amount"] = types.Float64PointerValue(d.Savings.Amount)
		vals["savings_currency"] = str(d.Savings.Currency)
	}

	if d.Zone != nil {
		vals["cloud_id"] = i64(d.Zone.Id)
		vals["cloud_name"] = str(d.Zone.Name)
	}

	return types.ObjectValue(recommendationType().AttrTypes, vals)
}

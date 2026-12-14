// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package instances

import (
	"context"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

// fixtureInstance is an instance with every filterable field populated, so a
// test can target any one of them.
func fixtureInstance() sdk.ListInstances200ResponseAllOfInstancesInner {
	return sdk.ListInstances200ResponseAllOfInstancesInner{
		Id:          new(int64(94)),
		Uuid:        new("1c7b9c3e-0f7a-4c5c-9a3e-2b1d0f6e8a11"),
		AccountId:   new(int64(1)),
		Name:        new("web-01"),
		DisplayName: new("Web 01"),
		Description: *sdk.NewNullableString(new("front end")),
		Status:      new("running"),
		Environment: *sdk.NewNullableString(new("production")),
		HostName:    new("web-01.example.com"),
		InstanceType: &sdk.ListInstances200ResponseAllOfInstancesInnerInstanceType{
			Id:   new(int64(5)),
			Code: new("mvm"),
			Name: new("HVM"),
		},
		Layout: &sdk.ListInstances200ResponseAllOfInstancesInnerLayout{
			Id:   new(int64(8)),
			Name: new("Single HVM"),
		},
		Plan: *sdk.NewNullableListInstances200ResponseAllOfInstancesInnerPlan(
			&sdk.ListInstances200ResponseAllOfInstancesInnerPlan{
				Id:   new(int64(11)),
				Code: new("kvm-vm-1024"),
				Name: new("1 CPU, 1GB Memory"),
			}),
		Cloud: &sdk.ListInstances200ResponseAllOfInstancesInnerCloud{
			Id:   new(int64(3)),
			Name: new("hvm"),
			Type: new("mvm"),
		},
		Group: *sdk.NewNullableListInstances200ResponseAllOfInstancesInnerGroup(
			&sdk.ListInstances200ResponseAllOfInstancesInnerGroup{
				Id:   new(int64(7)),
				Name: new("Production"),
			}),
		Cluster: &sdk.ListInstances200ResponseAllOfInstancesInnerCluster{
			Id:   new(int64(2)),
			Name: new("Duck"),
		},
		Tenant: *sdk.NewNullableListInstances200ResponseAllOfInstancesInnerTenant(
			&sdk.ListInstances200ResponseAllOfInstancesInnerTenant{
				Id:   new(int64(1)),
				Name: new("Master"),
			}),
		CreatedBy: &sdk.ListInstances200ResponseAllOfInstancesInnerCreatedBy{
			Id:       new(int64(63)),
			Username: new("admin"),
		},
	}
}

func TestFieldValue(t *testing.T) {
	t.Parallel()

	inst := fixtureInstance()

	cases := map[string]string{
		"name":                "web-01",
		"display_name":        "Web 01",
		"description":         "front end",
		"status":              "running",
		"environment":         "production",
		"host_name":           "web-01.example.com",
		"uuid":                "1c7b9c3e-0f7a-4c5c-9a3e-2b1d0f6e8a11",
		"instance_type_code":  "mvm",
		"instance_type_name":  "HVM",
		"layout_name":         "Single HVM",
		"plan_code":           "kvm-vm-1024",
		"plan_name":           "1 CPU, 1GB Memory",
		"cloud_id":            "3",
		"cloud_name":          "hvm",
		"group_id":            "7",
		"group_name":          "Production",
		"cluster_name":        "Duck",
		"tenant_id":           "1",
		"created_by_username": "admin",
	}

	for field, want := range cases {
		got, ok := fieldValue(&inst, field)
		if !ok {
			t.Errorf("fieldValue(%q) reported no value", field)

			continue
		}

		if got != want {
			t.Errorf("fieldValue(%q) = %q, want %q", field, got, want)
		}
	}
}

// Every filterable field of a bare instance is absent, and an absent field
// cannot match — including the nested ones, whose parent object is nil.
func TestFieldValueAbsent(t *testing.T) {
	t.Parallel()

	inst := sdk.ListInstances200ResponseAllOfInstancesInner{}

	for _, field := range []string{
		"name", "display_name", "description", "status", "environment", "host_name",
		"uuid", "instance_type_code", "instance_type_name", "layout_name", "plan_code",
		"plan_name", "cloud_id", "cloud_name", "group_id", "group_name", "cluster_name",
		"tenant_id", "created_by_username", "not_a_field",
	} {
		if v, ok := fieldValue(&inst, field); ok {
			t.Errorf("fieldValue(%q) = %q on an empty instance, want no value", field, v)
		}
	}
}

// tenant_id falls back to accountId when the API returns no nested tenant:
// both name the owning tenant.
func TestTenantIDFallsBackToAccountID(t *testing.T) {
	t.Parallel()

	inst := sdk.ListInstances200ResponseAllOfInstancesInner{AccountId: new(int64(4))}

	if got := tenantID(&inst); got == nil || *got != 4 {
		t.Errorf("tenantID = %v, want 4 from accountId", got)
	}

	inst = fixtureInstance()
	inst.AccountId = new(int64(99))

	if got := tenantID(&inst); got == nil || *got != 1 {
		t.Errorf("tenantID = %v, want 1 from the nested tenant", got)
	}
}

func filterSet(t *testing.T, blocks ...FilterValue) types.Set {
	t.Helper()

	vals := make([]attr.Value, 0, len(blocks))
	for _, b := range blocks {
		vals = append(vals, b)
	}

	set, d := types.SetValue(FilterValue{}.Type(context.Background()), vals)
	if d.HasError() {
		t.Fatalf("building the fixture failed: %v", d)
	}

	return set
}

func filterBlock(t *testing.T, field string, values ...string) FilterValue {
	t.Helper()

	return FilterValue{
		Name:   types.StringValue(field),
		Values: strSet(t, values...),
		state:  attr.ValueStateKnown,
	}
}

func TestCompileFilters(t *testing.T) {
	t.Parallel()

	var diags diag.Diagnostics

	ctx := context.Background()

	if got := compileFilters(ctx, types.SetNull(FilterValue{}.Type(ctx)), &diags); got != nil {
		t.Errorf("null filter set = %v, want nil", got)
	}

	compiled := compileFilters(ctx, filterSet(t,
		filterBlock(t, "name", "^web", "db$"),
		filterBlock(t, "status", "running"),
	), &diags)

	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	if len(compiled) != 2 {
		t.Fatalf("compiled %d blocks, want 2", len(compiled))
	}

	byField := map[string]int{}
	for _, c := range compiled {
		byField[c.field] = len(c.res)
	}

	if byField["name"] != 2 || byField["status"] != 1 {
		t.Errorf("compiled = %v, want name:2 status:1", byField)
	}

	// An invalid expression is reported with the value and the field, and
	// nothing is compiled.
	var bad diag.Diagnostics

	if got := compileFilters(ctx, filterSet(t, filterBlock(t, "name", "(")), &bad); got != nil {
		t.Errorf("invalid expression compiled to %v, want nil", got)
	}

	if !bad.HasError() {
		t.Fatal("expected a diagnostic for an invalid expression")
	}

	if detail := bad.Errors()[0].Detail(); !regexp.MustCompile(`"\(" for filter "name"`).MatchString(detail) {
		t.Errorf("diagnostic = %q, want it to name the value and the field", detail)
	}
}

// Within a block any value may match; across blocks every block must.
func TestMatchesFilters(t *testing.T) {
	t.Parallel()

	inst := fixtureInstance()

	compile := func(field string, values ...string) compiledFilter {
		res := make([]*regexp.Regexp, 0, len(values))
		for _, v := range values {
			res = append(res, regexp.MustCompile(v))
		}

		return compiledFilter{field: field, res: res}
	}

	cases := []struct {
		name    string
		filters []compiledFilter
		want    bool
	}{
		{"no filters", nil, true},
		{"one value matches", []compiledFilter{compile("name", "^web")}, true},
		{"any value in a block", []compiledFilter{compile("name", "^db", "^web")}, true},
		{"no value in a block", []compiledFilter{compile("name", "^db", "^app")}, false},
		{"all blocks", []compiledFilter{compile("name", "^web"), compile("status", "running")}, true},
		{"one block fails", []compiledFilter{compile("name", "^web"), compile("status", "stopped")}, false},
		{"unanchored matches inside", []compiledFilter{compile("name", "eb-0")}, true},
		{"anchored does not", []compiledFilter{compile("name", "^eb-0$")}, false},
		{"case-sensitive", []compiledFilter{compile("name", "^WEB")}, false},
		{"numeric id as text", []compiledFilter{compile("cloud_id", "^3$")}, true},
		{"nested field", []compiledFilter{compile("plan_code", "^kvm-")}, true},
		{"nested cluster field", []compiledFilter{compile("cluster_name", "^Duck$")}, true},
	}

	for _, tc := range cases {
		if got := matchesFilters(&inst, tc.filters); got != tc.want {
			t.Errorf("%s: matchesFilters = %v, want %v", tc.name, got, tc.want)
		}
	}

	// A field the instance lacks fails the block even against a match-all
	// expression: there is no value for it to match.
	bare := sdk.ListInstances200ResponseAllOfInstancesInner{Id: new(int64(1))}
	if matchesFilters(&bare, []compiledFilter{compile("name", ".*")}) {
		t.Error("an absent field matched a match-all expression")
	}
}

func TestPhraseFromFilters(t *testing.T) {
	t.Parallel()

	compile := func(field string, values ...string) compiledFilter {
		res := make([]*regexp.Regexp, 0, len(values))
		for _, v := range values {
			res = append(res, regexp.MustCompile(v))
		}

		return compiledFilter{field: field, res: res}
	}

	cases := []struct {
		name    string
		filters []compiledFilter
		want    string
		ok      bool
	}{
		{"anchored literal prefix", []compiledFilter{compile("name", "^web-")}, "web-", true},
		{"literal then pattern", []compiledFilter{compile("name", "web.*01")}, "web", true},
		{"whole literal", []compiledFilter{compile("name", "^web-01$")}, "web-01", true},
		{"pattern first offers nothing", []compiledFilter{compile("name", ".*web")}, "", false},
		{"alternation offers nothing", []compiledFilter{compile("name", "web|db")}, "", false},
		{"class first offers nothing", []compiledFilter{compile("name", "[wd]eb")}, "", false},
		{"two values are not narrowed", []compiledFilter{compile("name", "^web", "^db")}, "", false},
		{"display_name is not the server's name", []compiledFilter{compile("display_name", "^Web")}, "", false},
		{"other fields do not qualify", []compiledFilter{compile("status", "^running$")}, "", false},
		{"name block among others", []compiledFilter{
			compile("status", "running"), compile("name", "^web"),
		}, "web", true},
		{"no filters", nil, "", false},
	}

	for _, tc := range cases {
		got, ok := phraseFromFilters(tc.filters)
		if ok != tc.ok || got != tc.want {
			t.Errorf("%s: phraseFromFilters = (%q, %v), want (%q, %v)", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

// The phrase derived from a block must never exclude a name the block would
// accept: the server's substring match is case-insensitive and the derived
// prefix is contained in every match, so every accepted name contains it.
func TestPhraseFromFiltersNeverExcludesAMatch(t *testing.T) {
	t.Parallel()

	expressions := []string{"^web-", "web.*01", "^web-01$", "^Web[0-9]+", "prod(uction)?-"}
	names := []string{
		"web-01", "web-02", "WEB-01", "Web01", "Web9", "db-web-01", "production-web",
		"prod-db", "app-01", "",
	}

	for _, expr := range expressions {
		re := regexp.MustCompile(expr)
		phrase, ok := phraseFromFilters([]compiledFilter{{field: "name", res: []*regexp.Regexp{re}}})

		if !ok {
			continue
		}

		for _, name := range names {
			if !re.MatchString(name) {
				continue
			}

			// What the server does with the phrase: a case-insensitive substring.
			if !regexp.MustCompile("(?i)" + regexp.QuoteMeta(phrase)).MatchString(name) {
				t.Errorf("phrase %q from %q would exclude %q, which the block accepts", phrase, expr, name)
			}
		}
	}
}

func TestSelectInstancesDeduplicatesById(t *testing.T) {
	t.Parallel()

	a := fixtureInstance()
	b := fixtureInstance()
	b.Id = new(int64(95))
	b.Name = new("web-02")
	aAgain := fixtureInstance()

	selected := selectInstances([]sdk.ListInstances200ResponseAllOfInstancesInner{a, b, aAgain}, nil)

	if len(selected) != 2 {
		t.Fatalf("selected %d instances, want 2 after de-duplication", len(selected))
	}

	// Order is as served.
	if *selected[0].Id != 94 || *selected[1].Id != 95 {
		t.Errorf("selected ids = %d, %d; want 94, 95", *selected[0].Id, *selected[1].Id)
	}
}

func TestSelectInstancesKeepsInstancesWithoutAnId(t *testing.T) {
	t.Parallel()

	noID := sdk.ListInstances200ResponseAllOfInstancesInner{Name: new("orphan")}

	selected := selectInstances([]sdk.ListInstances200ResponseAllOfInstancesInner{noID, noID}, nil)

	if len(selected) != 2 {
		t.Errorf("selected %d instances, want both kept when there is no id to de-duplicate on", len(selected))
	}
}

func TestSelectInstancesAppliesFiltersAfterDeduplication(t *testing.T) {
	t.Parallel()

	a := fixtureInstance()
	b := fixtureInstance()
	b.Id = new(int64(95))
	b.Status = new("stopped")

	filters := []compiledFilter{{field: "status", res: []*regexp.Regexp{regexp.MustCompile("^running$")}}}

	selected := selectInstances([]sdk.ListInstances200ResponseAllOfInstancesInner{a, b, a}, filters)

	if len(selected) != 1 || *selected[0].Id != 94 {
		t.Errorf("selected = %v, want only instance 94", selected)
	}
}

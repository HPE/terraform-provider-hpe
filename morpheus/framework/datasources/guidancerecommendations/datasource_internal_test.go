// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package guidancerecommendations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

// TestUnitListReadsEveryPageAndFilters pins the listing against a fake
// appliance: every page is read with the server-side filters repeated, the
// cloud filter is applied afterwards, and the shared fields of each
// type-specific item are decoded.
func TestUnitListReadsEveryPageAndFilters(t *testing.T) {
	t.Parallel()

	const total = 2*pageSize + 7

	mux := http.NewServeMux()
	mux.HandleFunc("/api/guidance", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		// The severity goes out in lower case, as the appliance stores it, and
		// the listing is asked for in id order so that paging is stable.
		if q.Get("type") != "Sizing" || q.Get("severity") != "warning" || q.Get("state") != "any" {
			t.Errorf("filters not repeated on every page: %s", r.URL.RawQuery)
		}

		if q.Get("sort") != "id" || q.Get("direction") != "asc" {
			t.Errorf("listing not asked for in id order: %s", r.URL.RawQuery)
		}

		maxN, _ := strconv.Atoi(q.Get("max"))
		offset, _ := strconv.Atoi(q.Get("offset"))

		end := offset + maxN
		if end > total {
			end = total
		}

		items := []map[string]any{}
		for i := offset; i < end; i++ {
			// Alternate clouds; the odd items carry the Azure-reservation shape's extras.
			item := map[string]any{
				"id": i + 1, "severity": "warning", "state": "open", "resolved": false,
				"actionTitle": "Resize", "refType": "ComputeServer", "refId": 1000 + i, "refName": "vm-" + strconv.Itoa(i),
				"type":    map[string]any{"id": 2, "name": "Sizing", "code": "size"},
				"savings": map[string]any{"amount": 12.5, "currency": "SEK"},
				"zone":    map[string]any{"id": 1 + i%2, "name": "cloud-" + strconv.Itoa(1+i%2)},
			}
			if i%2 == 1 {
				item["config"] = map[string]any{"services": map[string]any{"azureVms": map[string]any{}}}
			}

			items = append(items, item)
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"discoveries": items, "meta": map[string]any{"total": total, "max": maxN, "offset": offset},
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := sdk.NewConfiguration()
	cfg.Servers[0].URL = srv.URL
	client := sdk.NewAPIClient(cfg)

	got, err := list(context.Background(), client, Model{
		Type:     types.StringValue("Sizing"),
		Severity: types.StringValue("Warning"),
		State:    types.StringValue("any"),
		CloudId:  types.Int64Value(2),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Half the items are in cloud 2 (the odd ones).
	if want := total / 2; len(got) != want {
		t.Fatalf("got %d recommendations for cloud 2, want %d", len(got), want)
	}

	first := got[0]
	if first.Type == nil || *first.Type.Code != "size" || first.Savings == nil || *first.Savings.Amount != 12.5 ||
		first.Zone == nil || *first.Zone.Id != 2 || first.RefName == nil || *first.RefName != "vm-1" {
		t.Errorf("shared fields not decoded: %+v", first)
	}

	v, diags := toValue(&first)
	if diags.HasError() {
		t.Fatal(diags)
	}

	obj := v.(types.Object).Attributes()
	if obj["savings_currency"].(types.String).ValueString() != "SEK" || obj["cloud_name"].(types.String).ValueString() != "cloud-2" {
		t.Errorf("object mapping: %v", obj)
	}
}

// TestUnitListReportsApplianceErrors pins that a failed listing is reported
// with the appliance's message rather than as an empty result.
func TestUnitListReportsApplianceErrors(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"success":false,"msg":"Access denied"}`))
	}))
	defer srv.Close()

	cfg := sdk.NewConfiguration()
	cfg.Servers[0].URL = srv.URL

	_, err := list(context.Background(), sdk.NewAPIClient(cfg), Model{})
	if err == nil || err.Error() != "GET /api/guidance failed (403): Access denied" {
		t.Fatalf("error = %v", err)
	}
}

// fakeGuidance serves total recommendations in full pages; reportTotal says
// whether the response carries meta.total.
func fakeGuidance(t *testing.T, total int, reportTotal bool) *sdk.APIClient {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		maxN, _ := strconv.Atoi(q.Get("max"))
		offset, _ := strconv.Atoi(q.Get("offset"))

		items := []map[string]any{}
		for i := offset; i < min(offset+maxN, total); i++ {
			items = append(items, map[string]any{"id": i + 1})
		}

		body := map[string]any{"discoveries": items}
		if reportTotal {
			body["meta"] = map[string]any{"total": total}
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)

	cfg := sdk.NewConfiguration()
	cfg.Servers[0].URL = srv.URL

	return sdk.NewAPIClient(cfg)
}

// TestUnitListReadsPastThePageBound pins that a listing longer than maxPages
// pages is read completely when the appliance reports its total.
func TestUnitListReadsPastThePageBound(t *testing.T) {
	t.Parallel()

	const total = maxPages*pageSize + 3*pageSize + 7

	got, err := list(context.Background(), fakeGuidance(t, total, true), Model{})
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != total {
		t.Fatalf("got %d recommendations, want %d", len(got), total)
	}
}

// TestUnitListRefusesAnUnboundedListing pins that a listing which neither ends
// nor reports a total is an error, never a silently incomplete result.
func TestUnitListRefusesAnUnboundedListing(t *testing.T) {
	t.Parallel()

	got, err := list(context.Background(), fakeGuidance(t, (maxPages+5)*pageSize, false), Model{})
	if err == nil {
		t.Fatalf("got %d recommendations and no error, want a refusal", len(got))
	}

	if !strings.Contains(err.Error(), "cannot be read completely") {
		t.Errorf("error = %v", err)
	}
}

// TestUnitListEndsWithoutATotal pins that a listing without a total ends on an
// empty page, including the largest one the request bound allows: the last
// request is the empty page that ends it.
func TestUnitListEndsWithoutATotal(t *testing.T) {
	t.Parallel()

	for _, total := range []int{0, pageSize + 1, (maxPages-1)*pageSize - 1, (maxPages - 1) * pageSize} {
		got, err := list(context.Background(), fakeGuidance(t, total, false), Model{})
		if err != nil {
			t.Fatalf("%d recommendations: %v", total, err)
		}

		if len(got) != total {
			t.Errorf("got %d recommendations, want %d", len(got), total)
		}
	}
}

// cappedGuidance serves total recommendations at most pageCap per request,
// whatever max asks for; reportTotal says whether the response carries
// meta.total.
func cappedGuidance(t *testing.T, total, pageCap int, reportTotal bool) *sdk.APIClient {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))

		items := []map[string]any{}
		for i := offset; i < min(offset+pageCap, total); i++ {
			items = append(items, map[string]any{"id": i + 1})
		}

		body := map[string]any{"discoveries": items}
		if reportTotal {
			body["meta"] = map[string]any{"total": total}
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)

	cfg := sdk.NewConfiguration()
	cfg.Servers[0].URL = srv.URL

	return sdk.NewAPIClient(cfg)
}

// TestUnitListReadsAnApplianceThatCapsItsPages pins that an appliance serving
// fewer recommendations per request than were asked for is still read to the
// end, whether or not it reports a total: the offset advances by what was
// returned, and without a total the walk goes on to an empty page rather
// than stopping at the first short one. Nothing is skipped or read twice.
func TestUnitListReadsAnApplianceThatCapsItsPages(t *testing.T) {
	t.Parallel()

	const (
		pageCap = 25
		total   = 3*pageSize + 7
	)

	for name, reportTotal := range map[string]bool{"with a total": true, "without a total": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := list(context.Background(), cappedGuidance(t, total, pageCap, reportTotal), Model{})
			if err != nil {
				t.Fatal(err)
			}

			if len(got) != total {
				t.Fatalf("got %d recommendations, want %d", len(got), total)
			}

			for i := range got {
				if got[i].Id != int64(i+1) {
					t.Fatalf("recommendation %d has id %d, want %d: a page was skipped or read twice", i, got[i].Id, i+1)
				}
			}
		})
	}
}

// TestUnitListRefusesACappedListingItCannotFinish pins that a capped listing
// with no total that outlasts the request bound is an error, never a
// silently incomplete result.
func TestUnitListRefusesACappedListingItCannotFinish(t *testing.T) {
	t.Parallel()

	got, err := list(context.Background(), cappedGuidance(t, maxPages+5, 1, false), Model{})
	if err == nil {
		t.Fatalf("got %d recommendations and no error, want a refusal", len(got))
	}

	if !strings.Contains(err.Error(), "cannot be read completely") {
		t.Errorf("error = %v", err)
	}
}

// TestUnitListEndsWhenTheTotalIsNeverReached pins that an appliance reporting
// a total larger than it serves ends on an empty page instead of looping.
func TestUnitListEndsWhenTheTotalIsNeverReached(t *testing.T) {
	t.Parallel()

	const served = pageSize + 3

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		maxN, _ := strconv.Atoi(q.Get("max"))
		offset, _ := strconv.Atoi(q.Get("offset"))

		items := []map[string]any{}
		for i := offset; i < min(offset+maxN, served); i++ {
			items = append(items, map[string]any{"id": i + 1})
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"discoveries": items, "meta": map[string]any{"total": served + 50}})
	}))
	t.Cleanup(srv.Close)

	cfg := sdk.NewConfiguration()
	cfg.Servers[0].URL = srv.URL

	got, err := list(context.Background(), sdk.NewAPIClient(cfg), Model{})
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != served {
		t.Errorf("got %d recommendations, want the %d the appliance served", len(got), served)
	}
}

// TestUnitListStateFilter pins what is sent for state: nothing when it is not
// set, which the appliance answers with the open recommendations only, and the
// value as given otherwise, ignored included.
func TestUnitListStateFilter(t *testing.T) {
	t.Parallel()

	var got []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if _, sent := q["state"]; sent {
			got = append(got, q.Get("state"))
		} else {
			got = append(got, "<not sent>")
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"discoveries": []any{}, "meta": map[string]any{"total": 0}})
	}))
	t.Cleanup(srv.Close)

	cfg := sdk.NewConfiguration()
	cfg.Servers[0].URL = srv.URL
	client := sdk.NewAPIClient(cfg)

	for _, state := range []types.String{
		types.StringNull(), types.StringValue("any"), types.StringValue("processed"), types.StringValue("ignored"),
	} {
		if _, err := list(context.Background(), client, Model{State: state}); err != nil {
			t.Fatal(err)
		}
	}

	if want := []string{"<not sent>", "any", "processed", "ignored"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("state sent as %v, want %v", got, want)
	}
}

// TestUnitListRefusesAListingServedAsItsFirstPage pins the community-licence
// case: the appliance serves the first page whatever offset is asked for and
// still reports the full total. The listing used to come back as that page
// repeated until the total was reached; it is now refused as incomplete.
func TestUnitListRefusesAListingServedAsItsFirstPage(t *testing.T) {
	t.Parallel()

	const firstPage, total = 25, 60

	requests := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++

		items := []map[string]any{}
		for i := 0; i < firstPage; i++ {
			items = append(items, map[string]any{"id": i + 1})
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"discoveries": items, "meta": map[string]any{"total": total, "offset": 0}})
	}))
	t.Cleanup(srv.Close)

	cfg := sdk.NewConfiguration()
	cfg.Servers[0].URL = srv.URL

	got, err := list(context.Background(), sdk.NewAPIClient(cfg), Model{})
	if err == nil {
		t.Fatalf("got %d recommendations and no error, want the listing refused as incomplete", len(got))
	}

	if !strings.Contains(err.Error(), "25 of 60") || !strings.Contains(err.Error(), "community licence") {
		t.Errorf("got error %q, want it to say what was read and why", err)
	}

	if requests != 2 {
		t.Errorf("made %d requests, want 2: the repeat is noticed on the second page", requests)
	}
}

// TestUnitListKeepsEachRecommendationOnce pins that a row served on two pages,
// as happens when rows shift between requests, appears once in the result, and
// that a listing which fits in the first page is unaffected.
func TestUnitListKeepsEachRecommendationOnce(t *testing.T) {
	t.Parallel()

	// Three rows over two pages, the second page repeating the last row of the first.
	pages := map[string][]int{"0": {1, 2}, "2": {2, 3}}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		items := []map[string]any{}
		for _, id := range pages[r.URL.Query().Get("offset")] {
			items = append(items, map[string]any{"id": id})
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"discoveries": items, "meta": map[string]any{"total": 3}})
	}))
	t.Cleanup(srv.Close)

	cfg := sdk.NewConfiguration()
	cfg.Servers[0].URL = srv.URL

	got, err := list(context.Background(), sdk.NewAPIClient(cfg), Model{})
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 3 || got[0].Id != 1 || got[1].Id != 2 || got[2].Id != 3 {
		t.Errorf("got %+v, want ids 1, 2 and 3 once each", got)
	}
}

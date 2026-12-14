// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package priceset

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

// fakePageCap is the most records the fake appliance serves per request,
// whatever max asks for, so a lookup that reads one page misses the rest.
const fakePageCap = 25

// fakePriceSet is a record of the fake appliance; inactive marks one that was deleted,
// which the appliance keeps and lists when inactive records are asked for.
type fakePriceSet struct {
	name, code string
	inactive   bool
}

// fakePriceSets serves GET /api/price-sets in capped pages and
// GET /api/price-sets/{id}.
func fakePriceSets(t *testing.T, sets []fakePriceSet) *sdk.APIClient {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/price-sets", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("includeInactive") != "true" {
			t.Errorf("inactive price sets not requested on every page: %s", r.URL.RawQuery)
		}

		offset, _ := strconv.Atoi(q.Get("offset"))
		end := min(offset+fakePageCap, len(sets))

		items := []map[string]any{}
		for i := offset; i < end; i++ {
			items = append(items, map[string]any{
				"id": i + 1, "name": sets[i].name, "code": sets[i].code, "active": !sets[i].inactive,
			})
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"priceSets": items, "meta": map[string]any{"total": len(sets), "offset": offset},
		})
	})
	mux.HandleFunc("/api/price-sets/", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/api/price-sets/"))

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"priceSet": map[string]any{"id": id, "name": sets[id-1].name, "code": sets[id-1].code},
		})
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	cfg := sdk.NewConfiguration()
	cfg.Servers[0].URL = srv.URL

	return sdk.NewAPIClient(cfg)
}

func somePriceSets(n int) []fakePriceSet {
	sets := make([]fakePriceSet, n)
	for i := range sets {
		sets[i] = fakePriceSet{name: "wanted-" + strconv.Itoa(i), code: "wanted.code." + strconv.Itoa(i)}
	}

	return sets
}

// TestUnitGetPriceSetByFilterReadsEveryPage pins that an exact name or code
// match beyond the first page is found.
func TestUnitGetPriceSetByFilterReadsEveryPage(t *testing.T) {
	t.Parallel()

	sets := somePriceSets(3*fakePageCap + 4)
	sets[2*fakePageCap+3] = fakePriceSet{name: "wanted", code: "wanted.code"}
	client := fakePriceSets(t, sets)

	want := int64(2*fakePageCap + 4)

	byName, err := getPriceSetByFilter(context.Background(), "wanted", "", client)
	if err != nil {
		t.Fatal(err)
	}

	if byName.Id == nil || *byName.Id != want {
		t.Errorf("by name: got price set %v, want id %d", byName.Id, want)
	}

	byCode, err := getPriceSetByFilter(context.Background(), "", "wanted.code", client)
	if err != nil {
		t.Fatal(err)
	}

	if byCode.Id == nil || *byCode.Id != want {
		t.Errorf("by code: got price set %v, want id %d", byCode.Id, want)
	}
}

// TestUnitGetPriceSetByFilterSeesLaterDuplicate pins that a second match on a
// later page makes the lookup ambiguous rather than being missed.
func TestUnitGetPriceSetByFilterSeesLaterDuplicate(t *testing.T) {
	t.Parallel()

	sets := somePriceSets(3*fakePageCap + 4)
	sets[1].name = "wanted"
	sets[2*fakePageCap+3].name = "wanted"

	_, err := getPriceSetByFilter(context.Background(), "wanted", "", fakePriceSets(t, sets))
	if err == nil || !strings.HasPrefix(err.Error(), ErrorMultiplePriceSets) {
		t.Fatalf("got error %v, want %q", err, ErrorMultiplePriceSets)
	}

	// The error names the ids that matched, in order, so one can be picked.
	if want := "ids 2, " + strconv.Itoa(2*fakePageCap+4) + " match name \"wanted\""; !strings.Contains(err.Error(), want) {
		t.Errorf("got error %q, want it to contain %q", err, want)
	}
}

// TestUnitPriceSetToModelMapsNestedTenant pins that each nested price carries
// the tenant that owns it, and null for a system price.
func TestUnitPriceSetToModelMapsNestedTenant(t *testing.T) {
	t.Parallel()

	var ps sdk.GetPriceSets200ResponsePriceSet

	body := `{"id": 7, "name": "set", "prices": [
		{"id": 1, "name": "owned", "account": {"id": 42, "name": "tenant"}},
		{"id": 2, "name": "system"}
	]}`
	if err := json.Unmarshal([]byte(body), &ps); err != nil {
		t.Fatal(err)
	}

	model, diags := priceSetToModel(context.Background(), &ps)
	if diags.HasError() {
		t.Fatal(diags)
	}

	var prices []PricesValue
	if d := model.Prices.ElementsAs(context.Background(), &prices, false); d.HasError() {
		t.Fatal(d)
	}

	got := map[string]string{}
	for _, p := range prices {
		got[p.Name.ValueString()] = p.TenantId.String()
	}

	if got["owned"] != "42" || got["system"] != "<null>" {
		t.Errorf("nested tenant ids = %v, want owned 42 and system null", got)
	}
}

// TestUnitGetPriceSetByFilterNoMatch pins that substring matches are not accepted.
func TestUnitGetPriceSetByFilterNoMatch(t *testing.T) {
	t.Parallel()

	_, err := getPriceSetByFilter(context.Background(), "wanted", "", fakePriceSets(t, somePriceSets(2*fakePageCap)))
	if err == nil || err.Error() != ErrorNoPriceSetFound {
		t.Errorf("got error %v, want %q", err, ErrorNoPriceSetFound)
	}
}

// TestUnitGetPriceSetByFilterPrefersTheActiveMatch pins the lookup against
// deactivated records. Deleting a price set only deactivates it, and a price set
// whose code changes is replaced, so one active price set routinely shares its
// name with deactivated ones. The lookup resolves to the active one, as it did
// before inactive records were listed, instead of failing as ambiguous.
func TestUnitGetPriceSetByFilterPrefersTheActiveMatch(t *testing.T) {
	t.Parallel()

	records := somePriceSets(2*fakePageCap + 2)
	records[3] = fakePriceSet{name: "wanted", code: "old.code", inactive: true}
	records[fakePageCap+5] = fakePriceSet{name: "wanted", code: "new.code"}
	records[2*fakePageCap] = fakePriceSet{name: "wanted", code: "older.code", inactive: true}

	got, err := getPriceSetByFilter(context.Background(), "wanted", "", fakePriceSets(t, records))
	if err != nil {
		t.Fatal(err)
	}

	if want := int64(fakePageCap + 6); got.Id == nil || *got.Id != want {
		t.Errorf("got price set %v, want the active one, id %d", got.Id, want)
	}
}

// TestUnitGetPriceSetByFilterFallsBackToAnInactiveMatch pins that a price set that
// exists only as a deactivated record is still found by name, and that two
// such records are ambiguous.
func TestUnitGetPriceSetByFilterFallsBackToAnInactiveMatch(t *testing.T) {
	t.Parallel()

	records := somePriceSets(fakePageCap + 2)
	records[7] = fakePriceSet{name: "retired", code: "retired.code", inactive: true}

	got, err := getPriceSetByFilter(context.Background(), "retired", "", fakePriceSets(t, records))
	if err != nil {
		t.Fatal(err)
	}

	if got.Id == nil || *got.Id != 8 {
		t.Errorf("got price set %v, want the inactive one, id 8", got.Id)
	}

	records[fakePageCap] = fakePriceSet{name: "retired", code: "retired.code.2", inactive: true}

	_, err = getPriceSetByFilter(context.Background(), "retired", "", fakePriceSets(t, records))
	if err == nil || !strings.HasPrefix(err.Error(), ErrorMultiplePriceSets) {
		t.Errorf("two inactive matches: got error %v, want %q", err, ErrorMultiplePriceSets)
	}
}

// TestUnitGetPriceSetByFilterTwoActiveMatchesAreAmbiguous pins that inactive
// records do not hide a real ambiguity between active ones.
func TestUnitGetPriceSetByFilterTwoActiveMatchesAreAmbiguous(t *testing.T) {
	t.Parallel()

	records := somePriceSets(fakePageCap)
	records[1] = fakePriceSet{name: "wanted", code: "a"}
	records[2] = fakePriceSet{name: "wanted", code: "b", inactive: true}
	records[9] = fakePriceSet{name: "wanted", code: "c"}

	_, err := getPriceSetByFilter(context.Background(), "wanted", "", fakePriceSets(t, records))
	if err == nil || !strings.Contains(err.Error(), "ids 2, 10 match") {
		t.Errorf("got error %v, want the two active ids only", err)
	}
}

// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package price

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

// fakePrice is a record of the fake appliance; inactive marks one that was deleted,
// which the appliance keeps and lists when inactive records are asked for.
type fakePrice struct {
	name, code string
	inactive   bool
}

// fakePrices serves GET /api/prices in capped pages and GET /api/prices/{id}.
func fakePrices(t *testing.T, prices []fakePrice) *sdk.APIClient {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/prices", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("includeInactive") != "true" {
			t.Errorf("inactive prices not requested on every page: %s", r.URL.RawQuery)
		}

		offset, _ := strconv.Atoi(q.Get("offset"))
		end := min(offset+fakePageCap, len(prices))

		items := []map[string]any{}
		for i := offset; i < end; i++ {
			items = append(items, map[string]any{
				"id": i + 1, "name": prices[i].name, "code": prices[i].code, "active": !prices[i].inactive,
			})
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"prices": items, "meta": map[string]any{"total": len(prices), "offset": offset},
		})
	})
	mux.HandleFunc("/api/prices/", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/api/prices/"))

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"price": map[string]any{"id": id, "name": prices[id-1].name, "code": prices[id-1].code},
		})
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	cfg := sdk.NewConfiguration()
	cfg.Servers[0].URL = srv.URL

	return sdk.NewAPIClient(cfg)
}

func somePrices(n int) []fakePrice {
	prices := make([]fakePrice, n)
	for i := range prices {
		prices[i] = fakePrice{name: "wanted-" + strconv.Itoa(i), code: "wanted.code." + strconv.Itoa(i)}
	}

	return prices
}

// TestUnitGetPriceByFilterReadsEveryPage pins that an exact name or code
// match beyond the first page is found.
func TestUnitGetPriceByFilterReadsEveryPage(t *testing.T) {
	t.Parallel()

	prices := somePrices(3*fakePageCap + 4)
	prices[2*fakePageCap+3] = fakePrice{name: "wanted", code: "wanted.code"}
	client := fakePrices(t, prices)

	want := int64(2*fakePageCap + 4)

	byName, err := getPriceByFilter(context.Background(), "wanted", "", client)
	if err != nil {
		t.Fatal(err)
	}

	if byName.Id == nil || *byName.Id != want {
		t.Errorf("by name: got price %v, want id %d", byName.Id, want)
	}

	byCode, err := getPriceByFilter(context.Background(), "", "wanted.code", client)
	if err != nil {
		t.Fatal(err)
	}

	if byCode.Id == nil || *byCode.Id != want {
		t.Errorf("by code: got price %v, want id %d", byCode.Id, want)
	}
}

// TestUnitGetPriceByFilterSeesLaterDuplicate pins that a second match on a
// later page makes the lookup ambiguous rather than being missed.
func TestUnitGetPriceByFilterSeesLaterDuplicate(t *testing.T) {
	t.Parallel()

	prices := somePrices(3*fakePageCap + 4)
	prices[1].name = "wanted"
	prices[2*fakePageCap+3].name = "wanted"

	_, err := getPriceByFilter(context.Background(), "wanted", "", fakePrices(t, prices))
	if err == nil || !strings.HasPrefix(err.Error(), ErrorMultiplePrices) {
		t.Fatalf("got error %v, want %q", err, ErrorMultiplePrices)
	}

	// The error names the ids that matched, in order, so one can be picked.
	if want := "ids 2, " + strconv.Itoa(2*fakePageCap+4) + " match name \"wanted\""; !strings.Contains(err.Error(), want) {
		t.Errorf("got error %q, want it to contain %q", err, want)
	}
}

// TestUnitGetPriceByFilterNoMatch pins that substring matches are not accepted.
func TestUnitGetPriceByFilterNoMatch(t *testing.T) {
	t.Parallel()

	_, err := getPriceByFilter(context.Background(), "wanted", "", fakePrices(t, somePrices(2*fakePageCap)))
	if err == nil || err.Error() != ErrorNoPriceFound {
		t.Errorf("got error %v, want %q", err, ErrorNoPriceFound)
	}
}

// TestUnitGetPriceByFilterPrefersTheActiveMatch pins the lookup against
// deactivated records. Deleting a price only deactivates it, and a price
// whose code changes is replaced, so one active price routinely shares its
// name with deactivated ones. The lookup resolves to the active one, as it did
// before inactive records were listed, instead of failing as ambiguous.
func TestUnitGetPriceByFilterPrefersTheActiveMatch(t *testing.T) {
	t.Parallel()

	records := somePrices(2*fakePageCap + 2)
	records[3] = fakePrice{name: "wanted", code: "old.code", inactive: true}
	records[fakePageCap+5] = fakePrice{name: "wanted", code: "new.code"}
	records[2*fakePageCap] = fakePrice{name: "wanted", code: "older.code", inactive: true}

	got, err := getPriceByFilter(context.Background(), "wanted", "", fakePrices(t, records))
	if err != nil {
		t.Fatal(err)
	}

	if want := int64(fakePageCap + 6); got.Id == nil || *got.Id != want {
		t.Errorf("got price %v, want the active one, id %d", got.Id, want)
	}
}

// TestUnitGetPriceByFilterFallsBackToAnInactiveMatch pins that a price that
// exists only as a deactivated record is still found by name, and that two
// such records are ambiguous.
func TestUnitGetPriceByFilterFallsBackToAnInactiveMatch(t *testing.T) {
	t.Parallel()

	records := somePrices(fakePageCap + 2)
	records[7] = fakePrice{name: "retired", code: "retired.code", inactive: true}

	got, err := getPriceByFilter(context.Background(), "retired", "", fakePrices(t, records))
	if err != nil {
		t.Fatal(err)
	}

	if got.Id == nil || *got.Id != 8 {
		t.Errorf("got price %v, want the inactive one, id 8", got.Id)
	}

	records[fakePageCap] = fakePrice{name: "retired", code: "retired.code.2", inactive: true}

	_, err = getPriceByFilter(context.Background(), "retired", "", fakePrices(t, records))
	if err == nil || !strings.HasPrefix(err.Error(), ErrorMultiplePrices) {
		t.Errorf("two inactive matches: got error %v, want %q", err, ErrorMultiplePrices)
	}
}

// TestUnitGetPriceByFilterTwoActiveMatchesAreAmbiguous pins that inactive
// records do not hide a real ambiguity between active ones.
func TestUnitGetPriceByFilterTwoActiveMatchesAreAmbiguous(t *testing.T) {
	t.Parallel()

	records := somePrices(fakePageCap)
	records[1] = fakePrice{name: "wanted", code: "a"}
	records[2] = fakePrice{name: "wanted", code: "b", inactive: true}
	records[9] = fakePrice{name: "wanted", code: "c"}

	_, err := getPriceByFilter(context.Background(), "wanted", "", fakePrices(t, records))
	if err == nil || !strings.Contains(err.Error(), "ids 2, 10 match") {
		t.Errorf("got error %v, want the two active ids only", err)
	}
}

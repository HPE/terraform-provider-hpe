// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

package budget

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

// fakeBudgets serves GET /api/budgets in capped pages and GET /api/budgets/{id}.
func fakeBudgets(t *testing.T, names []string) *sdk.APIClient {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/budgets", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		offset, _ := strconv.Atoi(q.Get("offset"))

		end := min(offset+fakePageCap, len(names))

		items := []map[string]any{}
		for i := offset; i < end; i++ {
			items = append(items, map[string]any{"id": i + 1, "name": names[i]})
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"budgets": items, "meta": map[string]any{"total": len(names), "offset": offset},
		})
	})
	mux.HandleFunc("/api/budgets/", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/api/budgets/"))

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"budget": map[string]any{"id": id, "name": names[id-1]},
		})
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	cfg := sdk.NewConfiguration()
	cfg.Servers[0].URL = srv.URL

	return sdk.NewAPIClient(cfg)
}

func budgetNames(n int) []string {
	names := make([]string, n)
	for i := range names {
		names[i] = "wanted-" + strconv.Itoa(i)
	}

	return names
}

// TestUnitGetBudgetByNameReadsEveryPage pins that an exact match beyond the
// first page is found.
func TestUnitGetBudgetByNameReadsEveryPage(t *testing.T) {
	t.Parallel()

	names := budgetNames(3*fakePageCap + 4)
	names[2*fakePageCap+3] = "wanted"

	got, err := getBudgetByName(context.Background(), "wanted", fakeBudgets(t, names))
	if err != nil {
		t.Fatal(err)
	}

	if want := int64(2*fakePageCap + 4); got.Id == nil || *got.Id != want {
		t.Errorf("got budget %v, want id %d", got.Id, want)
	}
}

// TestUnitGetBudgetByNameSeesLaterDuplicate pins that a second match on a
// later page makes the name ambiguous rather than being missed.
func TestUnitGetBudgetByNameSeesLaterDuplicate(t *testing.T) {
	t.Parallel()

	names := budgetNames(3*fakePageCap + 4)
	names[1] = "wanted"
	names[2*fakePageCap+3] = "wanted"

	_, err := getBudgetByName(context.Background(), "wanted", fakeBudgets(t, names))
	if err == nil || !strings.HasPrefix(err.Error(), ErrorMultipleBudgets) || !strings.Contains(err.Error(), "ids ") {
		t.Errorf("got error %v, want %q naming the ids", err, ErrorMultipleBudgets)
	}
}

// TestUnitGetBudgetByNameNoMatch pins that substring matches are not accepted.
func TestUnitGetBudgetByNameNoMatch(t *testing.T) {
	t.Parallel()

	_, err := getBudgetByName(context.Background(), "wanted", fakeBudgets(t, budgetNames(2*fakePageCap)))
	if err == nil || err.Error() != ErrorNoBudgetFound {
		t.Errorf("got error %v, want %q", err, ErrorNoBudgetFound)
	}
}

// TestUnitIntervalsKeepSpendPrecision pins that an interval's spend reaches
// the state as the decimal the appliance returned: 0.12 stays 0.12 and is not
// narrowed to single precision on the way (0.11999999731779099).
func TestUnitIntervalsKeepSpendPrecision(t *testing.T) {
	t.Parallel()

	var stats sdk.GetBudgets200ResponseAllOfBudgetStats

	body := `{"intervals": [
		{"index": 0, "budget": 100.5, "cost": 0.12},
		{"index": 1, "budget": 250.25, "cost": 1234567.89},
		{"index": 2, "budget": 10}
	]}`
	if err := json.Unmarshal([]byte(body), &stats); err != nil {
		t.Fatal(err)
	}

	list, diags := intervalsToList(context.Background(), &stats)
	if diags.HasError() {
		t.Fatal(diags)
	}

	var intervals []IntervalsValue
	if d := list.ElementsAs(context.Background(), &intervals, false); d.HasError() {
		t.Fatal(d)
	}

	if len(intervals) != 3 {
		t.Fatalf("got %d intervals, want 3", len(intervals))
	}

	if got := intervals[0].Cost.ValueFloat64(); got != 0.12 {
		t.Errorf("interval 0 cost = %v, want 0.12", strconv.FormatFloat(got, 'g', -1, 64))
	}

	if got := intervals[1].Cost.ValueFloat64(); got != 1234567.89 {
		t.Errorf("interval 1 cost = %v, want 1234567.89", strconv.FormatFloat(got, 'g', -1, 64))
	}

	if !intervals[2].Cost.IsNull() {
		t.Errorf("interval 2 cost = %v, want null when the appliance reports none", intervals[2].Cost)
	}
}

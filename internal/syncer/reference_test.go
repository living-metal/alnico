package syncer

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func jsonNames(t reflect.Type) []string {
	var names []string
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" && f.Anonymous {
			names = append(names, jsonNames(f.Type)...)
		} else {
			names = append(names, name)
		}
	}
	return names
}

// docs/reference.md promises these names for all of v1. Adding an optional
// field means extending this list and the page. Never remove or rename one.
func TestV1Fields(t *testing.T) {
	page, err := os.ReadFile("../../docs/reference.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		value any
		names string
	}{
		{Report{}, "inventory_coverage rescan_of commit_unknown schema_version deliveries run_id query plan_digest as_of checkpoint committed_pages traversal_complete imports repeats inventory_counts webhooks conflicts coverage unconfirmed next_step"},
		{Manifest{}, "schema_version connector query run_id partial coverage sha256"},
		{Observation{}, "schema_version balance_transaction_id scope kind record_id amount_minor currency status provider_revision sale_id occurred_at observation_id channel provider_event_id observed_at revision action revision_state conflict"},
	} {
		want := strings.Fields(tc.names)
		if got := jsonNames(reflect.TypeOf(tc.value)); !slices.Equal(got, want) {
			t.Errorf("%T fields changed:\n got %v\nwant %v", tc.value, got, want)
		}
		for _, name := range want {
			if !strings.Contains(string(page), "`"+name+"`") {
				t.Errorf("%T.%s is missing from docs/reference.md", tc.value, name)
			}
		}
	}
}

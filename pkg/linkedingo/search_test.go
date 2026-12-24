package linkedingo

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func searchFixture(t *testing.T, raw string) ([]SearchResult, error) {
	t.Helper()
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || !strings.Contains(r.URL.RawQuery, "keyword:Sample%20Name,types:") {
			t.Error("unexpected search request")
		}
		return voyagerReply(raw), nil
	})
	return c.Search(t.Context(), "Sample Name")
}

func TestSearchTypeaheadOrder(t *testing.T) {
	var ranked, included []string
	var want []string
	for i := 1; i <= 10; i++ {
		id := fmt.Sprintf("urn:li:fsd_profile:p%d", i)
		want = append(want, id)
		ranked = append(ranked, fmt.Sprintf(`{"targetEntityViewModel":{"entity":{"*profile":%q,"conversation":null}}}`, id))
	}
	// The profile pool has a different order from the ten ranked hits.
	for _, i := range []int{4, 10, 5, 3, 7, 9, 8, 2, 6, 1} {
		included = append(included, fmt.Sprintf(`{"$type":%q,"entityUrn":%q,"firstName":"Sample","lastName":"Name","publicIdentifier":"p%d"}`, searchProfileType, want[i-1], i))
	}
	raw := fmt.Sprintf(`{"data":{"data":{"messagingDashMessagingTypeaheadByTypeaheadKeyword":{"elements":[%s]}}},"included":[%s]}`, strings.Join(ranked, ","), strings.Join(included, ","))
	rows, err := searchFixture(t, raw)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, row := range rows {
		got = append(got, row.ProfileURN.String())
		if row.PublicIdentifier != row.ProfileURN.ID() || row.FirstName != "Sample" {
			t.Error("profile fields paired with wrong identity")
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("result order %v, want %v", got, want)
	}
}

func TestSearchTypeaheadMembership(t *testing.T) {
	const pool = `[{"$type":"com.linkedin.voyager.dash.identity.profile.Profile","entityUrn":"urn:li:fsd_profile:extra"},{"$type":"other","entityUrn":"urn:li:fsd_profile:wrong"},{"$type":"com.linkedin.voyager.dash.identity.profile.Profile","entityUrn":"urn:li:fsd_profile:peer"}]`
	const ref = `{"targetEntityViewModel":{"entity":{"*profile":"urn:li:fsd_profile:peer"}}}`
	const group = `{"targetEntityViewModel":{"entity":{"conversation":{"*profile":"urn:li:fsd_profile:extra"}}}}`
	for _, tc := range []struct {
		name, data string
		want       []string
		bad        bool
	}{
		{"members only", `{"elements":[` + group + "," + ref + "," + ref + `]}`, []string{"peer"}, false},
		{"groups only", `{"elements":[` + group + `]}`, nil, false},
		{"direct ref", `{"elements":[{"*profile":"urn:li:fsd_profile:peer"}]}`, []string{"peer"}, false},
		{"reference array", `{"*elements":["urn:li:fsd_profile:peer","urn:li:fsd_profile:extra"]}`, []string{"peer", "extra"}, false},
		{"explicit empty", `{"elements":[]}`, nil, false},
		{"missing profile", `{"elements":[{"targetEntityViewModel":{"entity":{"*profile":"urn:li:fsd_profile:absent"}}}]}`, nil, true},
		{"wrong type", `{"elements":[{"targetEntityViewModel":{"entity":{"*profile":"urn:li:fsd_profile:wrong"}}}]}`, nil, true},
		{"malformed collection", `{"elements":null}`, nil, true},
		{"rejected", `{"errors":[{}],"elements":[` + ref + `]}`, nil, true},
		{"legacy pool only", "", []string{"extra", "peer"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			envelope := map[string]json.RawMessage{"included": json.RawMessage(pool)}
			if tc.data != "" {
				envelope["data"] = json.RawMessage(`{"messagingDashMessagingTypeaheadByTypeaheadKeyword":` + tc.data + `}`)
			}
			raw, err := json.Marshal(envelope)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := searchFixture(t, string(raw))
			if (err != nil) != tc.bad {
				t.Fatalf("err=%v, want error=%v", err, tc.bad)
			}
			var got []string
			for _, row := range rows {
				got = append(got, row.ProfileURN.ID())
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("ids=%v, want %v", got, tc.want)
			}
		})
	}
}

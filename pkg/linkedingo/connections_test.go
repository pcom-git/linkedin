package linkedingo

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestGetConnectionsResolvesOnlyListedReferences(t *testing.T) {
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/voyager/api/relationships/dash/connections" || r.URL.Query().Get("start") != "40" || r.URL.Query().Get("q") != "search" {
			t.Fatalf("unexpected query %s", r.URL)
		}
		body := `{"data":{"*elements":["urn:li:fsd_connection:one"],"paging":{"start":40,"count":20,"total":42}},"included":[{"entityUrn":"urn:li:fsd_connection:one","*connectedMemberResolutionResult":"urn:li:fsd_profile:target","createdAt":123},{"entityUrn":"urn:li:fsd_profile:target","firstName":"Alice","lastName":"Doe","publicIdentifier":"alice","headline":{"text":"Engineer"}},{"entityUrn":"urn:li:fsd_profile:other","firstName":"Other"}]}`
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	page, err := c.GetConnections(context.Background(), 40, 20)
	if err != nil || len(page.Elements) != 1 || page.Elements[0].RecipientURN != "urn:li:fsd_profile:target" || page.Elements[0].Headline != "Engineer" || page.Total == nil || *page.Total != 42 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
}

func TestGetConnectionsRejectsMissingReferences(t *testing.T) {
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"data":{"*elements":["missing"],"paging":{"start":0,"count":1}},"included":[]}`))}, nil
	})
	if _, err := c.GetConnections(context.Background(), 0, 20); err == nil {
		t.Fatal("missing reference must not be silently skipped")
	}
}

func TestGetConnectionsEmptyPage(t *testing.T) {
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"data":{"*elements":[],"paging":{"start":0,"count":20,"total":0}},"included":[]}`))}, nil
	})
	page, err := c.GetConnections(context.Background(), 0, 20)
	if err != nil || page.Elements == nil || len(page.Elements) != 0 || page.HasMore {
		t.Fatalf("page=%+v err=%v", page, err)
	}
}

func TestConnectionsBareMemberAndOptionalDecorations(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		bad              bool
	}{
		{"bare", `{"data":{"*elements":["urn:li:fsd_connection:1"],"paging":{"start":0,"count":20}},"included":[{"entityUrn":"urn:li:fsd_connection:1","connectedMember":"urn:li:fsd_profile:one","createdAt":123}]}`, "", false},
		{"indexed", `{"data":{"elements":[{"connectedMember":"urn:li:fsd_profile:one","createdAt":123}]},"included":[{"entityUrn":"urn:li:fsd_profile:other","firstName":"Unrelated"},{"entityUrn":"urn:li:fsd_profile:one","firstName":"One"}]}`, "One", false},
		{"conflicting inline metadata", `{"data":{"elements":[{"connectedMember":"urn:li:fsd_profile:one","connectedMemberResolutionResult":{"entityUrn":"urn:li:fsd_profile:other"}}]}}`, "", true},
		{"conflicting reference", `{"data":{"elements":[{"connectedMember":"urn:li:fsd_profile:one","*connectedMemberResolutionResult":"urn:li:fsd_profile:other"}]}}`, "", true},
		{"invalid member", `{"data":{"elements":[{"connectedMember":"urn:li:member:1"}]}}`, "", true},
		{"partial failure", `{"errors":[{}],"data":{"elements":[]}}`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := postTestClient(func(r *http.Request) (*http.Response, error) { return voyagerReply(tc.body), nil })
			page, err := c.GetConnections(t.Context(), 0, 20)
			if (err != nil) != tc.bad {
				t.Fatal(err)
			}
			if !tc.bad && (len(page.Elements) != 1 || page.Elements[0].RecipientURN != "urn:li:fsd_profile:one" || page.Elements[0].FirstName != tc.want || page.Elements[0].ConnectedAt != 123) {
				t.Fatalf("bad result: %+v", page)
			}
		})
	}
}

func TestConnectionStatusWhenProfileUnavailable(t *testing.T) {
	for _, tc := range []struct {
		status       int
		target, want string
		calls        int
	}{
		{404, "one", "connected", 2}, {404, "other", "unknown", 2}, {403, "one", "", 1}, {401, "one", "", 1},
	} {
		calls := 0
		c := postTestClient(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				res := voyagerReply(`{"status":404}`)
				res.StatusCode = tc.status
				return res, nil
			}
			if !strings.HasSuffix(r.URL.Path, "/connections") || r.Method != "GET" || calls != 2 {
				t.Fatal("unexpected follow-up")
			}
			return voyagerReply(`{"data":{"elements":[{"connectedMember":"urn:li:fsd_profile:one"}]}}`), nil
		})
		got, err := c.GetConnectionStatus(t.Context(), NewURN("urn:li:fsd_profile:"+tc.target))
		if got != tc.want || calls != tc.calls || (err != nil) != (tc.want == "") {
			t.Fatalf("%+v got=%q calls=%d err=%v", tc, got, calls, err)
		}
	}
}

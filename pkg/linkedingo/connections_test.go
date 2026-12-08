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

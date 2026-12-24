package linkedingo

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestPostRejectionStatus(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"action", `{"value":{"data":{"createContentcreationDashShares":null},"errors":[{"message":"private-detail","extensions":{"status":429}}]}}`, 429},
		{"top level", `{"errors":[{"extensions":{"status":403}}]}`, 403},
		{"operation", `{"data":{"createContentcreationDashShares":{"errors":[{"extensions":{"status":503}}]}}}`, 503},
		{"partial response", `{"value":{"data":{"createContentcreationDashShares":{"shareUrn":"urn:li:share:1"}},"errors":[{"extensions":{"status":429}}]}}`, 429},
		{"same status", `{"errors":[{"extensions":{"status":429}},{"extensions":{"status":429}}]}`, 429},
		{"conflicting statuses", `{"errors":[{"extensions":{"status":403}},{"extensions":{"status":429}}]}`, 0},
		{"incomplete", `{"errors":[{},{"extensions":{"status":429}}]}`, 0},
		{"no status", `{"errors":[{"message":"private-detail 429","status":403}]}`, 0},
		{"not a number", `{"errors":[{"extensions":{"status":"bad"}}]}`, 0},
		{"invalid errors", `{"errors":{"extensions":{"status":429}}}`, 0},
		{"not an error", `{"errors":[{"extensions":{"status":200}}]}`, 0},
		{"out of range", `{"errors":[{"extensions":{"status":600}}]}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := postTestClient(func(*http.Request) (*http.Response, error) {
				calls++
				resp := voyagerReply(tc.body)
				resp.Header.Set("X-RestLi-Id", "urn:li:share:1")
				return resp, nil
			})
			got, err := client.CreatePost(t.Context(), CreatePostParams{Text: "example"})
			if calls != 1 || got != nil || !errors.Is(err, errVoyagerRejected) {
				t.Fatalf("expected one rejected post, calls=%d err=%v", calls, err)
			}
			if strings.Contains(err.Error(), "private-detail") {
				t.Fatal("upstream text leaked")
			}
			var upstream *ResponseError
			if errors.As(err, &upstream) != (tc.status != 0) || (upstream != nil && upstream.StatusCode != tc.status) {
				t.Fatalf("expected status %d, got %v", tc.status, err)
			}
			if errors.Is(err, ErrPostOutcomeUnknown) != (tc.status >= 500) {
				t.Fatalf("wrong write outcome: %v", err)
			}
		})
	}
}

func TestPostRejectionScope(t *testing.T) {
	post, err := parsePostReceipt([]byte(`{"value":{"errors":[],"data":{"createContentcreationDashShares":{"shareUrn":"urn:li:share:1"}}},"included":[{"errors":[{"extensions":{"status":429}}]}]}`), "")
	if err != nil || post.PostURN != "urn:li:share:1" {
		t.Fatalf("unexpected result: %v, %v", post, err)
	}
	_, err = unwrapVoyager([]byte(`{"errors":[{"extensions":{"status":429}}]}`))
	if err != errVoyagerRejected {
		t.Fatalf("unexpected change to other operations: %v", err)
	}
}

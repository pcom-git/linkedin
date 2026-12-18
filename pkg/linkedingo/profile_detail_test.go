package linkedingo

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestGetUserProfileByURN(t *testing.T) {
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("memberIdentity") != "ACo123" {
			t.Fatal("incorrect member identity")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"elements":[{"entityUrn":"urn:li:fsd_profile:ACo123","firstName":"Ray","headline":"Engineer","publicIdentifier":"ray-g"}]}`))}, nil
	})
	result, err := c.GetUserProfileByURN(context.Background(), NewURN("urn:li:fsd_profile:ACo123"))
	if err != nil || !strings.Contains(string(result), `"headline":"Engineer"`) {
		t.Fatalf("result=%s err=%v", result, err)
	}
}

func TestGetUserProfileByURNRejectsMismatchedProfile(t *testing.T) {
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"elements":[{"entityUrn":"urn:li:fsd_profile:other"}]}`))}, nil
	})
	if _, err := c.GetUserProfileByURN(context.Background(), NewURN("urn:li:fsd_profile:ACo123")); err == nil {
		t.Fatal("expected mismatch error")
	}
}

func TestPublicProfileRequiresExactResolvedMember(t *testing.T) {
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{`{"data":{"*elements":["urn:li:fsd_profile:a"]},"included":[{"entityUrn":"urn:li:fsd_profile:b","publicIdentifier":"other"},{"entityUrn":"urn:li:fsd_profile:a","publicIdentifier":"alice"}]}`, true},
		{`{"elements":[{"entityUrn":"urn:li:fsd_profile:a","publicIdentifier":"bob"}]}`, false},
		{`{"elements":[{"entityUrn":"urn:li:fsd_profile:a"}]}`, false},
		{`{"elements":[],"errors":[{}]}`, false},
	} {
		c := postTestClient(func(r *http.Request) (*http.Response, error) { return voyagerReply(tc.body), nil })
		_, err := c.GetUserProfileByPublicID(t.Context(), "alice")
		if (err == nil) != tc.ok {
			t.Fatalf("%s: %v", tc.body, err)
		}
	}
}

func TestGraphQLPartialDataRejected(t *testing.T) {
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		return voyagerReply(`{"data":{"messengerConversationsByCategoryQuery":{"elements":[]}},"errors":[{"message":"denied"}]}`), nil
	})
	if _, err := c.GetConversationsPage(t.Context(), ""); err == nil {
		t.Fatal("accepted partial page")
	}
}

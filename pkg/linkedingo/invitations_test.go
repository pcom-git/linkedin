package linkedingo

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestSendConnectionInvitation(t *testing.T) {
	calls := 0
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Query().Get("action") != "verifyQuotaAndCreateV2" {
			t.Fatal("wrong action")
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Fatal("bad body")
		}
		invitee := body["invitee"].(map[string]any)["inviteeUnion"].(map[string]any)["memberProfile"]
		if invitee != "urn:li:fsd_profile:target" || body["customMessage"] != "hi" {
			t.Fatal("bad payload")
		}
		return &http.Response{StatusCode: 201, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})
	if err := c.SendConnectionInvitation(context.Background(), NewURN("urn:li:fsd_profile:target"), "hi"); err != nil || calls != 1 {
		t.Fatalf("%v calls=%d", err, calls)
	}
}
func TestInvitationFailureDoesNotRetry(t *testing.T) {
	calls := 0
	c := postTestClient(func(*http.Request) (*http.Response, error) { calls++; return nil, errors.New("lost") })
	err := c.SendConnectionInvitation(context.Background(), NewURN("urn:li:fsd_profile:target"), "")
	if !errors.Is(err, ErrPostOutcomeUnknown) || calls != 1 {
		t.Fatalf("%v calls=%d", err, calls)
	}
}
func TestConnectionStatusOnlyMatchedRelationship(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"elements":[{"entityUrn":"urn:li:fsd_profile:target","memberRelationship":{"memberDistance":"DISTANCE_1"}}]}`, "connected"},
		{`{"elements":[{"entityUrn":"urn:li:fsd_profile:target","*memberRelationship":"rel1"}],"included":[{"entityUrn":"rel2","memberDistance":"DISTANCE_1"},{"entityUrn":"rel1","memberDistance":"DISTANCE_2"}]}`, "not_connected"},
		{`{"elements":[{"entityUrn":"urn:li:fsd_profile:target"}],"included":[{"memberDistance":"DISTANCE_1"}]}`, "unknown"},
	} {
		c := postTestClient(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/connections") {
				if tc.want != "unknown" {
					t.Fatal("unexpected relationship fallback")
				}
				return voyagerReply(`{"data":{"elements":[]}}`), nil
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})
		got, err := c.GetConnectionStatus(context.Background(), NewURN("urn:li:fsd_profile:target"))
		if err != nil || got != tc.want {
			t.Fatalf("%s %v expected %s", got, err, tc.want)
		}
	}
}

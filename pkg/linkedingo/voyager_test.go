package linkedingo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rs/zerolog"
)

func voyagerReply(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestNormalizedConnectionStatus(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
		rejected        bool
	}{
		{"referenced", `{"data":{"*elements":["urn:li:fsd_profile:me"]},"included":[{"entityUrn":"unrelated","memberDistance":"DISTANCE_1"},{"entityUrn":"urn:li:fsd_profile:me","*memberRelationship":"relation"},{"entityUrn":"relation","distance":"DISTANCE_2"}]}`, "not_connected", false},
		{"inline", `{"data":{"elements":[{"entityUrn":"urn:li:fsd_profile:me","memberRelationship":{"distance":"FIRST_DEGREE"}}]}}`, "connected", false},
		{"unknown enum", `{"elements":[{"entityUrn":"urn:li:fsd_profile:me","memberRelationship":{"distance":"NEW_ENUM"}}]}`, "unknown", false},
		{"unresolved relation", `{"elements":[{"entityUrn":"urn:li:fsd_profile:me","*memberRelationship":"absent","memberRelationship":{"distance":"FIRST_DEGREE"}}]}`, "unknown", false},
		{"wrong identity", `{"data":{"*elements":["urn:li:fsd_profile:other"]},"included":[{"entityUrn":"urn:li:fsd_profile:other","memberRelationship":{"distance":"DISTANCE_1"}}]}`, "", true},
		{"missing entity", `{"data":{"*elements":["urn:li:fsd_profile:me"]},"included":[]}`, "", true},
		{"ambiguous", `{"data":{"elements":[{},{}]}}`, "", true},
		{"denied", `{"errors":[{}],"data":{"elements":[]}}`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := postTestClient(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/connections") {
					if tc.want != "unknown" {
						t.Fatal("unexpected relationship fallback")
					}
					return voyagerReply(`{"data":{"elements":[]}}`), nil
				}
				return voyagerReply(tc.raw), nil
			})
			got, err := client.GetConnectionStatus(t.Context(), NewURN("urn:li:fsd_profile:me"))
			if got != tc.want || (err != nil) != tc.rejected {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func TestPostReceiptVariants(t *testing.T) {
	for _, tc := range []struct {
		name, raw, header, post, activity string
		want                              error
	}{
		{"action", `{"$metadata":{"isGraphQLActionResponse":true},"value":{"data":{"createContentcreationDashShares":{"entity":{"entityUrn":"urn:li:fsd_share:urn:li:share:754"},"resourceKey":"urn:li:fsd_share:urn:li:share:754"}}}}`, "", "urn:li:share:754", "", nil},
		{"published", `{"value":{"data":{"createContentcreationDashShares":{"entity":{"entityUrn":"urn:li:fsd_share:754","status":{"lifecycleState":{"PublishedState":{},"UnpublishedState":null}}}}}}}`, "", "urn:li:share:754", "", nil},
		{"unpublished", `{"value":{"data":{"createContentcreationDashShares":{"entity":{"entityUrn":"urn:li:fsd_share:754","status":{"lifecycleState":{"PublishedState":null,"UnpublishedState":{}}}}}}}}`, "", "", "", ErrPostOutcomeUnknown},
		{"numeric action", `{"value":{"data":{"createContentcreationDashShares":{"resourceKey":"urn:li:fsd_share:754"}}}}`, "", "urn:li:share:754", "", nil},
		{"action rejected", `{"value":{"data":{"createContentcreationDashShares":{}},"errors":[{}]}}`, "urn:li:share:754", "", "", errVoyagerRejected},
		{"wrong action", `{"value":{"data":{"entityUrn":"urn:li:share:754"}}}`, "", "", "", ErrPostOutcomeUnknown},
		{"malformed action", `{"value":{"data":{"createContentcreationDashShares":null}}}`, "urn:li:share:754", "", "", ErrPostOutcomeUnknown},
		{"compound key", `{"data":{"data":{"createContentcreationDashShares":{"resourceKey":{"urn":"urn:li:ugcPost:42"},"activityUrn":"urn:li:activity:123"}}}}`, "", "urn:li:ugcPost:42", "urn:li:activity:123", nil},
		{"fallback", `{"data":{"createContentcreationDashShares":{"resourceKey":"bad","shareUrn":"urn:li:share:7536714457109110784","*entity":"urn:li:activity:99"}}}`, "", "urn:li:share:7536714457109110784", "urn:li:activity:99", nil},
		{"normalized entity", `{"data":{"createContentcreationDashShares":{"resourceKey":123,"*entity":"urn:li:fsd_share:urn:li:share:123"}}}`, "", "urn:li:share:123", "", nil},
		{"header", "", "urn%3Ali%3Aactivity%3A99", "urn:li:activity:99", "urn:li:activity:99", nil},
		{"denied", `{"data":{"errors":[{}]}}`, "urn:li:share:2", "", "", errVoyagerRejected},
		{"missing", "", "", "", "", ErrPostOutcomeUnknown},
		{"malformed", "{", "", "", "", ErrPostOutcomeUnknown},
		{"invalid id", `{"data":{"createContentcreationDashShares":{"shareUrn":"urn:li:share:abc"}}}`, "", "", "", ErrPostOutcomeUnknown},
		{"unrelated", `{"included":[{"entityUrn":"urn:li:activity:23"}]}`, "", "", "", ErrPostOutcomeUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := postTestClient(func(r *http.Request) (*http.Response, error) {
				calls++
				resp := voyagerReply(tc.raw)
				resp.Header.Set("X-RestLi-Id", tc.header)
				return resp, nil
			})
			got, err := client.CreatePost(t.Context(), CreatePostParams{Text: "test"})
			if calls != 1 || !errors.Is(err, tc.want) || err == nil && (got.PostURN != tc.post || got.ActivityURN != tc.activity) {
				t.Fatalf("calls=%d result=%+v err=%v", calls, got, err)
			}
		})
	}
}

func TestCommentMembershipAndCursor(t *testing.T) {
	const raw = `{"data":{"data":{"socialDashCommentsBySocialDetail":{"*elements":["b","a"],"metadata":{"paginationToken":"next"},"paging":{"total":3}}}},"included":[{"entityUrn":"a","commentary":{},"commenter":{}},{"entityUrn":"nested","commentary":{},"commenter":{}},{"entityUrn":"b","commentary":{},"*commenter":"member"}]}`
	client := postTestClient(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.URL.RawQuery, "paginationToken:a%2Bb%2F%3D%26%29") || len(r.URL.Query()) != 3 {
			t.Fatal(r.URL.RawQuery)
		}
		return voyagerReply(raw), nil
	})
	page, err := client.GetPostCommentsPage(t.Context(), "urn:li:activity:123", 0, 20, "a+b/=&)")
	if err != nil || len(page.Elements) != 2 || !strings.Contains(string(page.Elements[0]), `"b"`) || !strings.Contains(string(page.Elements[1]), `"a"`) || page.NextCursor != "next" || len(page.Included) != 3 {
		t.Fatalf("%+v, %v", page, err)
	}
}

func TestCommentEmptyPageAndErrors(t *testing.T) {
	for _, tc := range []struct {
		raw, previous, next, status string
		rejected                    bool
	}{
		{`{"data":{"*elements":[],"metadata":{"paginationToken":"next"},"paging":{"total":1}},"included":[{"commenter":{},"commentary":{}}]}`, "", "next", "unconfirmed", false},
		{`{"data":{"elements":[],"metadata":{"paginationToken":"repeat"}}}`, "repeat", "", "stalled", false},
		{`{"data":{"elements":[]}}`, "", "", "", false},
		{`{"data":{"*elements":["missing"]}}`, "", "", "", true},
		{`{"data":{"errors":[{}],"elements":[]}}`, "", "", "", true},
	} {
		client := postTestClient(func(*http.Request) (*http.Response, error) { return voyagerReply(tc.raw), nil })
		got, err := client.GetPostCommentsPage(t.Context(), "urn:li:activity:1", 0, 1, tc.previous)
		if (err != nil) != tc.rejected || err == nil && (got.NextCursor != tc.next || got.PaginationStatus != tc.status || len(got.Elements) != 0) {
			t.Fatalf("got %+v err=%v for %s", got, err, tc.raw)
		}
	}
}

func TestPostPaginationPreservesEnvelope(t *testing.T) {
	client := postTestClient(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if q.Get("paginationToken") != "a+b&" || q.Get("queryAfterTime") != "1234567890123" {
			t.Fatal(q)
		}
		return voyagerReply(`{"data":{"*elements":["a"],"metadata":{"paginationToken":"a+b&","queryAfterTime":"1234567890124"}},"included":[{"id":7536714457109110784}]}`), nil
	})
	raw, err := client.GetMyPostsPage(t.Context(), 1, 1, "a+b&", 1234567890123)
	var got voyagerObject
	if err != nil || json.Unmarshal(raw, &got) != nil || got["next_cursor"] != nil || string(got["pagination_status"]) != `"stalled"` || string(got["query_after_time"]) != "1234567890124" || string(got["included"]) != `[{"id":7536714457109110784}]` {
		t.Fatalf("%s %v", raw, err)
	}
}

func TestMessageWritesNeverReplay(t *testing.T) {
	for _, tc := range []struct {
		code int
		body string
	}{
		{0, ""}, {502, ""}, {503, ""}, {504, ""}, {200, "{}"}, {201, "not json"},
	} {
		calls := 0
		client := postTestClient(func(*http.Request) (*http.Response, error) {
			calls++
			if tc.code == 0 {
				return nil, io.ErrUnexpectedEOF
			}
			resp := voyagerReply(tc.body)
			resp.StatusCode = tc.code
			return resp, nil
		})
		_, err := client.SendMessage(t.Context(), NewURN("urn:li:msg_conversation:c"), SendMessageBody{Text: "hello"}, nil, "origin", ConversationStateAccepted)
		if calls != 1 || !errors.Is(err, ErrWriteOutcomeUnknown) {
			t.Fatalf("status=%d calls=%d err=%v", tc.code, calls, err)
		}
	}
}

func TestMissingConversationAndUpdate(t *testing.T) {
	client := postTestClient(func(*http.Request) (*http.Response, error) {
		return voyagerReply(`{"data":{},"included":[{"thumbnail":{}},{"entityUrn":"other"}]}`), nil
	})
	if _, err := client.GetConversationsPage(t.Context(), ""); !errors.Is(err, ErrMissingGraphQLData) {
		t.Fatal(err)
	}
	if _, err := client.GetFeedDashUpdates(t.Context(), NewURN("urn:li:fsd_update:1")); !errors.Is(err, ErrMissingGraphQLData) {
		t.Fatal(err)
	}
}

func TestSyncCheckpointsAreIndependent(t *testing.T) {
	var tokens []string
	client := postTestClient(func(r *http.Request) (*http.Response, error) {
		tokens = append(tokens, r.URL.Query().Get("variables"))
		return voyagerReply(`{"data":{"messengerConversationsBySyncToken":{"metadata":{"newSyncToken":"fresh"}}}}`), nil
	})
	var saved string
	client.handlers.ConversationsSyncToken = func(_ context.Context, v string) { saved = v }
	_, err := client.GetConversationsSince(t.Context(), "a+b&=")
	if err != nil || saved != "" || !strings.Contains(tokens[0], "syncToken:a+b&=") {
		t.Fatalf("%v %q %v", tokens, saved, err)
	}
	for range 2 {
		if _, err = client.GetConversationsBySyncToken(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(tokens[1], "syncToken") || !strings.Contains(tokens[2], "syncToken:fresh") || saved != "fresh" {
		t.Fatal(tokens, saved)
	}
}

func TestSignedUploadMetadata(t *testing.T) {
	const query = "z=signature%2Bvalue&a=1"
	for _, tc := range []struct {
		host, kind string
		ok         bool
	}{
		{"www.linkedin.com", "SINGLE", true},
		{"media.licdn.com", "SINGLE", true},
		{"media.licdn.com.attacker.invalid", "SINGLE", false},
		{"www.linkedin.com", "MULTIPART", false},
	} {
		calls := 0
		client := postTestClient(func(r *http.Request) (*http.Response, error) {
			calls++
			body, _ := io.ReadAll(r.Body)
			if calls == 1 {
				if !strings.Contains(string(body), `"mediaUploadType":"VIDEO_SHARING"`) {
					t.Fatal(string(body))
				}
				return voyagerReply(`{"data":{"value":{"urn":"urn:li:digitalmediaAsset:asset","type":"` + tc.kind + `","singleUploadUrl":"https://` + tc.host + `/upload?` + query + `","recipes":["video"],"singleUploadHeaders":{"x-meta":"required"}}}}`), nil
			}
			if r.Method != "PUT" || r.ContentLength != 4 || r.URL.RawQuery != query || r.Header.Get("X-Meta") != "required" || string(body) != "file" {
				t.Fatalf("unexpected upload %s", r.URL)
			}
			return voyagerReply(""), nil
		})
		got, err := client.UploadPostMedia(t.Context(), "VIDEO", "clip.mp4", "video/mp4", 4, io.LimitReader(strings.NewReader("file"), 4))
		if tc.ok && (err != nil || calls != 2 || string(got.Recipes) != `["video"]`) || !tc.ok && (err == nil || calls != 1) {
			t.Fatalf("%+v calls=%d err=%v", got, calls, err)
		}
	}
}

func TestCommentReceiptIdentity(t *testing.T) {
	const parent = "urn:li:comment:(activity:42,21)"
	for _, tc := range []struct {
		body, header, want string
		err                error
	}{
		{"", "7536714727809290240", "urn:li:comment:(activity:42,7536714727809290240)", nil},
		{`{"data":{"entityUrn":"urn:li:fsd_comment:(29,urn:li:activity:42)"}}`, "29", "urn:li:fsd_comment:(29,urn:li:activity:42)", nil},
		{`{"entityUrn":"urn:li:fsd_comment:(29,urn:li:activity:200)"}`, "", "", ErrPostOutcomeUnknown},
		{`{"errors":[{}]}`, "29", "", errVoyagerRejected},
	} {
		got, err := parseCommentReceipt([]byte(tc.body), tc.header, parent)
		if !errors.Is(err, tc.err) || err == nil && got.CommentURN != tc.want {
			t.Fatalf("%+v %v", got, err)
		}
	}
}

func TestCommentOffsetAndSort(t *testing.T) {
	const empty = `{"data":{"elements":[],"paging":{"start":0,"total":2},"metadata":{"paginationToken":"same"}}}`
	calls := 0
	client := postTestClient(func(r *http.Request) (*http.Response, error) {
		calls++
		v := r.URL.Query().Get("variables")
		if strings.Contains(v, "sortOrder:RELEVANCE") {
			return voyagerReply(empty), nil
		}
		if !strings.Contains(v, "sortOrder:REVERSE_CHRONOLOGICAL") {
			t.Fatal("wrong order")
		}
		if strings.Contains(v, "start:1,paginationToken:same") {
			return voyagerReply(`{"data":{"elements":[{"entityUrn":"two"}],"paging":{"start":1,"total":2},"metadata":{"paginationToken":"same"}}}`), nil
		}
		return voyagerReply(`{"data":{"elements":[{"entityUrn":"one"}],"paging":{"start":0,"total":2},"metadata":{"paginationToken":"same"}}}`), nil
	})
	const activity = "urn:li:activity:2"
	first, err := client.GetPostComments(t.Context(), activity, 0, 1)
	if err != nil || calls != 2 || first.SortOrder != CommentsByTime || first.NextStart == nil || *first.NextStart != 1 || first.NextCursor != "same" {
		t.Fatalf("first: %+v calls=%d err=%v", first, calls, err)
	}
	second, err := client.GetPostCommentsPageWithSort(t.Context(), activity, *first.NextStart, 1, first.NextCursor, first.SortOrder)
	if err != nil || calls != 3 || second.PaginationStatus != "complete" || second.NextStart != nil || second.NextCursor != "" || len(second.Elements) != 1 || string(second.Elements[0]) != `{"entityUrn":"two"}` {
		t.Fatalf("second: %+v err=%v", second, err)
	}
	original, err := client.GetPostCommentsPageWithSort(t.Context(), activity, 0, 1, "", CommentsByRelevance)
	if err != nil || calls != 4 || original.PaginationStatus != "unconfirmed" || original.NextStart != nil || original.NextCursor != "" {
		t.Fatalf("explicit: %+v calls=%d err=%v", original, calls, err)
	}
	if _, err = client.GetPostCommentsPageWithSort(t.Context(), activity, 0, 1, "", "unknown"); err == nil || calls != 4 {
		t.Fatal("invalid order sent")
	}
}

func TestCommentsNoBlindRetry(t *testing.T) {
	calls := 0
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		calls++
		return voyagerReply(`{"data":{"elements":[],"paging":{"start":0,"total":2},"metadata":{"paginationToken":"same"}}}`), nil
	})
	p, err := c.GetPostComments(t.Context(), "urn:li:activity:2", 0, 1)
	if err != nil || calls != 2 || p.PaginationStatus != "unconfirmed" || p.NextStart != nil || p.NextCursor != "" {
		t.Fatalf("empty: %+v err=%v", p, err)
	}
	p, err = c.GetPostCommentsPage(t.Context(), "urn:li:activity:2", 1, 1, "same")
	if err != nil || calls != 3 || p.PaginationStatus != "stalled" || p.NextStart != nil || p.NextCursor != "" {
		t.Fatalf("mismatch: %+v err=%v", p, err)
	}
}

func TestPostRefsOnlyPageMembers(t *testing.T) {
	raw := `{"data":{"*elements":["a"]},"included":[{"entityUrn":"b","updateMetadata":{"urn":"urn:li:activity:2","shareUrn":"urn:li:share:42"}},{"entityUrn":"a","updateMetadata":{"urn":"urn:li:activity:9","shareUrn":"urn:li:share:43"}}]}`
	c := postTestClient(func(*http.Request) (*http.Response, error) { return voyagerReply(raw), nil })
	c.userEntityURN = NewURN("urn:li:fsd_profile:self")
	result, err := c.GetMyPosts(t.Context(), 0, 1)
	var data struct {
		Refs []CreatePostResult `json:"post_refs"`
	}
	if err != nil || json.Unmarshal(result, &data) != nil || len(data.Refs) != 1 || data.Refs[0].ActivityURN != "urn:li:activity:9" || data.Refs[0].PostURN != "urn:li:share:43" {
		t.Fatalf("unexpected refs: %s err=%v", result, err)
	}
}

func TestRequestLogsExcludeQueryAndSearchContent(t *testing.T) {
	var output bytes.Buffer
	ctx := zerolog.New(&output).WithContext(t.Context())
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		return voyagerReply(`{"included":[{"$type":"private-kind","name":"private-payload"}]}`), nil
	})
	if _, err := c.Search(ctx, "secret-query"); err != nil {
		t.Fatal(err)
	}
	logs := output.String()
	if !strings.Contains(logs, "result_count") || !strings.Contains(logs, "req_id") {
		t.Fatal("no diagnostic logs")
	}
	for _, forbidden := range []string{"secret-query", "private-payload", "private-kind", "variables="} {
		if strings.Contains(logs, forbidden) {
			t.Fatal("private search information in debug output")
		}
	}
}

func TestLogoutClearedCookieOnly(t *testing.T) {
	for _, tc := range []struct {
		name, cookie string
		ok           bool
	}{
		{"epoch", "li_at=; Expires=Thu, 01 Jan 1970 00:00:00 GMT; Path=/", true},
		{"max age", "li_at=; Max-Age=0; Path=/", true},
		{"marker", `li_at="delete me"; Path=/`, true},
		{"wrong cookie", "other=; Max-Age=0; Path=/", false},
		{"updated auth", "li_at=new; Path=/", false},
		{"no deletion", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := postTestClient(func(r *http.Request) (*http.Response, error) {
				calls++
				res := voyagerReply("")
				res.StatusCode = 302
				res.Header.Set("Location", "/login")
				if tc.cookie != "" {
					res.Header.Set("Set-Cookie", tc.cookie)
				}
				return res, nil
			})
			if err := c.Logout(t.Context()); (err == nil) != tc.ok || calls != 1 || c.IsLoggedIn() {
				t.Fatalf("logout err=%v attempts=%d", err, calls)
			}
		})
	}
}

func TestRequestFailureRedactsCSRF(t *testing.T) {
	client := postTestClient(func(r *http.Request) (*http.Response, error) {
		return nil, io.ErrUnexpectedEOF
	})
	_, err := client.newAuthedRequest(http.MethodPost, "https://www.linkedin.com/uas/logout").
		WithQueryParam("csrfToken", "private-token").DoRaw(t.Context())
	if !errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(err.Error(), "private-token") {
		t.Fatal("transport failure lost its cause or exposed a token")
	}
}

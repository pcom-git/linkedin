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

type postRoundTripFunc func(*http.Request) (*http.Response, error)

func (f postRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func postTestClient(f postRoundTripFunc) *Client {
	jar := NewEmptyStringCookieJar()
	jar.SetCookies(CookieBaseURL, []*http.Cookie{{Name: "JSESSIONID", Value: "test"}})
	c := NewClient(context.Background(), NewURN("urn:li:fsd_profile:test"), jar, "", "", "", Handlers{})
	c.http.Transport = f
	return c
}

func TestPostDoesNotRetryAmbiguousFailure(t *testing.T) {
	attempts := 0
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		attempts++
		return nil, errors.New("connection lost")
	})
	_, err := c.CreatePost(context.Background(), CreatePostParams{Text: "test"})
	if !errors.Is(err, ErrPostOutcomeUnknown) || attempts != 1 {
		t.Fatalf("attempts=%d err=%v", attempts, err)
	}
}

func TestVideoPostIncludesRecipes(t *testing.T) {
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Variables struct {
				Post struct {
					Media map[string]json.RawMessage `json:"media"`
				} `json:"post"`
			} `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if string(body.Variables.Post.Media["nativeMediaSource"]) != `"PRE_RECORDED"` || string(body.Variables.Post.Media["recipes"]) != `["recipe"]` {
			t.Fatalf("unexpected video media: %s", body.Variables.Post.Media)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"data":{"data":{"createContentcreationDashShares":{"resourceKey":"urn:li:fsd_share:urn:li:share:123"}}}}`))}, nil
	})
	_, err := c.CreatePost(context.Background(), CreatePostParams{MediaURN: "urn:li:digitalmediaAsset:123", MediaCategory: "VIDEO", MediaRecipes: json.RawMessage(`["recipe"]`)})
	if err != nil {
		t.Fatal(err)
	}
}
func TestCreatePostUsesGraphQLAndExtractsURN(t *testing.T) {
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.Query().Get("queryId") == "" {
			t.Fatal("unexpected request")
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Fatal("invalid body")
		}
		post := body["variables"].(map[string]any)["post"].(map[string]any)
		if post["commentary"].(map[string]any)["text"] != "测试" {
			t.Fatal("missing content")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"data":{"data":{"createContentcreationDashShares":{"resourceKey":"urn:li:fsd_share:urn:li:share:123"}}}}`))}, nil
	})
	res, err := c.CreatePost(context.Background(), CreatePostParams{Text: "测试"})
	if err != nil || res.PostURN != "urn:li:share:123" {
		t.Fatalf("%+v %v", res, err)
	}
}
func TestCreatePostRejectsGraphQLErrorsEvenOn200(t *testing.T) {
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"errors":[{"message":"denied"}]}`))}, nil
	})
	_, err := c.CreatePost(context.Background(), CreatePostParams{Text: "测试"})
	if err == nil {
		t.Fatal("expected GraphQL error")
	}
}
func TestGetPostCommentsUsesActivityURNAndPagination(t *testing.T) {
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || !strings.Contains(r.URL.Query().Get("variables"), "urn:li:activity:123") || !strings.Contains(r.URL.Query().Get("variables"), "start:10") {
			t.Fatalf("bad request %s", r.URL.String())
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"data":{},"included":[{"entityUrn":"comment1","commentary":{"text":"hello"},"commenter":{}}]}`))}, nil
	})
	result, err := c.GetPostComments(context.Background(), "urn:li:activity:123", 10, 10)
	if err != nil || len(result.Elements) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestGetMyPostsIncludesCurrentProfileAndPagination(t *testing.T) {
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if q.Get("profileUrn") != "urn:li:fsd_profile:test" || q.Get("includeLongTermHistory") != "true" || q.Get("start") != "10" || q.Get("count") != "20" {
			t.Fatalf("unexpected query: %s", r.URL.RawQuery)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"elements":[]}`))}, nil
	})
	if _, err := c.GetMyPosts(context.Background(), 10, 20); err != nil {
		t.Fatal(err)
	}
}
func TestCreatePostCommentUsesActivityURN(t *testing.T) {
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["threadUrn"] != "urn:li:activity:123" {
			t.Fatal("bad body")
		}
		return &http.Response{StatusCode: 201, Header: http.Header{"X-Restli-Id": []string{"urn:li:comment:abc"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})
	_, err := c.CreatePostComment(context.Background(), "urn:li:activity:123", "hello")
	if err != nil {
		t.Fatal(err)
	}
}

func TestReplyPostCommentUsesCommentThread(t *testing.T) {
	parent := "urn:li:comment:(activity:7535651686841999360,7535660656839004161)"
	c := postTestClient(func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["threadUrn"] != parent {
			t.Fatalf("wrong comment thread: %v", body)
		}
		return &http.Response{StatusCode: 201, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})
	if _, err := c.ReplyPostComment(context.Background(), parent, "hello"); err != nil {
		t.Fatal(err)
	}
}

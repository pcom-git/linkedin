// Post and comment support uses LinkedIn's private Voyager endpoints.
package linkedingo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const DefaultCreatePostQueryID = "voyagerContentcreationDashShares.279996efa5064c01775d5aff003d9377"

var ErrPostOutcomeUnknown = errors.New("post request outcome is unknown; check LinkedIn before retrying")
var canonicalCommentURNPattern = regexp.MustCompile(`^urn:li:comment:\(activity:[0-9]+,[0-9]+\)$`)

type CreatePostParams struct {
	Text          string
	Visibility    string
	MediaURN      string
	MediaCategory string
	QueryID       string
	MediaRecipes  json.RawMessage
}
type CreatePostResult struct {
	PostURN     string `json:"post_urn"`
	ActivityURN string `json:"activity_urn,omitempty"`
}
type PostCommentResult struct {
	CommentURN string          `json:"comment_urn,omitempty"`
	Data       json.RawMessage `json:"data,omitempty"`
}
type PostComments struct {
	Elements []json.RawMessage `json:"elements"`
	Paging   json.RawMessage   `json:"paging,omitempty"`
	Included []json.RawMessage `json:"included,omitempty"`
}
type PostMedia struct {
	URN     URN
	Recipes json.RawMessage
}

func validateActivityURN(value string) bool {
	if !strings.HasPrefix(value, "urn:li:activity:") {
		return false
	}
	s := strings.TrimPrefix(value, "urn:li:activity:")
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
func (c *Client) postOnce(ctx context.Context, request *authedRequest) (*http.Response, []byte, error) {
	if request == nil {
		return nil, nil, ErrClientIsNil
	}
	if request.parseErr != nil {
		return nil, nil, request.parseErr
	}
	request.url.RawQuery = request.queryParams.Encode()
	resp, err := request.doRawRetry(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrPostOutcomeUnknown, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil || len(body) > 2<<20 {
		return resp, nil, fmt.Errorf("%w: response read failed", ErrPostOutcomeUnknown)
	}
	if resp.StatusCode >= 300 {
		if resp.StatusCode >= 500 {
			return resp, nil, fmt.Errorf("%w: upstream status %d", ErrPostOutcomeUnknown, resp.StatusCode)
		}
		re := &ResponseError{StatusCode: resp.StatusCode}
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			re.readBody(strings.NewReader(string(body)))
		}
		return resp, nil, re
	}
	return resp, body, nil
}
func (c *Client) CreatePost(ctx context.Context, p CreatePostParams) (*CreatePostResult, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	if strings.TrimSpace(p.Text) == "" && p.MediaURN == "" {
		return nil, errors.New("post text or media is required")
	}
	visibility := "ANYONE"
	switch p.Visibility {
	case "", "PUBLIC":
	case "CONNECTIONS":
		visibility = "CONNECTIONS_ONLY"
	default:
		return nil, errors.New("unsupported visibility")
	}
	if p.MediaURN != "" && (!strings.HasPrefix(p.MediaURN, "urn:li:") || (p.MediaCategory != "IMAGE" && p.MediaCategory != "VIDEO")) {
		return nil, errors.New("invalid post media")
	}
	id := p.QueryID
	if id == "" {
		id = os.Getenv("LINKEDIN_CREATE_POST_QUERY_ID")
	}
	if id == "" {
		id = DefaultCreatePostQueryID
	}
	if !strings.HasPrefix(id, "voyagerContentcreationDashShares.") {
		return nil, errors.New("invalid post query ID")
	}
	post := map[string]any{"allowedCommentersScope": "ALL", "intendedShareLifeCycleState": "PUBLISHED", "origin": "FEED", "visibilityDataUnion": map[string]any{"visibilityType": visibility}, "commentary": map[string]any{"text": p.Text, "attributesV2": []any{}}}
	if p.MediaURN != "" {
		if p.MediaCategory == "VIDEO" {
			post["media"] = map[string]any{"category": "VIDEO", "mediaUrn": p.MediaURN, "recipes": p.MediaRecipes, "nativeMediaSource": "PRE_RECORDED"}
		} else {
			post["media"] = map[string]any{"category": "IMAGE", "mediaUrn": p.MediaURN, "tapTargets": []any{}, "altText": ""}
		}
	}
	request := c.newAuthedRequest(http.MethodPost, linkedInVoyagerGraphQLURL).WithQueryParam("action", "execute").WithQueryParam("queryId", id).WithCSRF().WithXLIHeaders().WithHeader("accept", contentTypeJSON).WithContentType(contentTypeJSONPlaintextUTF8).WithJSONPayload(map[string]any{"variables": map[string]any{"post": post}, "queryId": id, "includeWebMetadata": true})
	_, body, err := c.postOnce(ctx, request)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Errors []json.RawMessage `json:"errors"`
		Data   struct {
			Errors []json.RawMessage `json:"errors"`
			Data   struct {
				Create struct {
					ResourceKey string `json:"resourceKey"`
					ShareURN    string `json:"shareUrn"`
					Entity      string `json:"*entity"`
				} `json:"createContentcreationDashShares"`
			} `json:"data"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return nil, ErrPostOutcomeUnknown
	}
	if len(parsed.Errors) > 0 || len(parsed.Data.Errors) > 0 {
		return nil, errors.New("LinkedIn rejected the post (GraphQL error)")
	}
	result := parsed.Data.Data.Create
	urn := result.ResourceKey
	if urn == "" {
		urn = result.ShareURN
	}
	if urn == "" {
		urn = result.Entity
	}
	urn = strings.TrimPrefix(urn, "urn:li:fsd_share:")
	if !strings.HasPrefix(urn, "urn:li:share:") && !strings.HasPrefix(urn, "urn:li:ugcPost:") && !strings.HasPrefix(urn, "urn:li:activity:") {
		return nil, ErrPostOutcomeUnknown
	}
	resultPost := &CreatePostResult{PostURN: urn}
	if validateActivityURN(urn) {
		resultPost.ActivityURN = urn
	}
	return resultPost, nil
}
func (c *Client) CreatePostComment(ctx context.Context, activityURN, text string) (*PostCommentResult, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	if !validateActivityURN(activityURN) || strings.TrimSpace(text) == "" {
		return nil, errors.New("activity URN and comment text are required")
	}
	return c.createCommentOnThread(ctx, activityURN, text)
}

// ReplyPostComment submits a reply to a canonical comment thread URN.
// LinkedIn's private reply API behavior has not been verified end to end.
func (c *Client) ReplyPostComment(ctx context.Context, commentURN, text string) (*PostCommentResult, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	if !canonicalCommentURNPattern.MatchString(commentURN) || strings.TrimSpace(text) == "" {
		return nil, errors.New("valid comment URN and reply text are required")
	}
	return c.createCommentOnThread(ctx, commentURN, text)
}

func (c *Client) createCommentOnThread(ctx context.Context, activityURN, text string) (*PostCommentResult, error) {
	u := "https://www.linkedin.com/voyager/api/voyagerSocialDashNormComments"
	request := c.newAuthedRequest(http.MethodPost, u).WithQueryParam("decorationId", "com.linkedin.voyager.dash.deco.social.NormComment-43").WithCSRF().WithXLIHeaders().WithHeader("accept", contentTypeJSON).WithContentType(contentTypeJSONPlaintextUTF8).WithJSONPayload(map[string]any{"commentary": map[string]any{"text": text, "attributesV2": []any{}, "$type": "com.linkedin.voyager.dash.common.text.TextViewModel"}, "threadUrn": activityURN})
	resp, body, err := c.postOnce(ctx, request)
	if err != nil {
		return nil, err
	}
	if len(body) > 0 && !json.Valid(body) {
		return nil, ErrPostOutcomeUnknown
	}
	commentURN := resp.Header.Get("X-Restli-Id")
	if commentURN == "" && len(body) > 0 {
		var result struct {
			Data struct {
				EntityURN string `json:"entityUrn"`
			} `json:"data"`
		}
		_ = json.Unmarshal(body, &result)
		commentURN = result.Data.EntityURN
	}
	return &PostCommentResult{CommentURN: commentURN, Data: json.RawMessage(body)}, nil
}
func (c *Client) GetPostComments(ctx context.Context, activityURN string, start, count int) (*PostComments, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	if !validateActivityURN(activityURN) || start < 0 || count < 1 || count > 100 {
		return nil, errors.New("valid activity URN, start and count are required")
	}
	var response struct {
		Data     json.RawMessage   `json:"data"`
		Included []json.RawMessage `json:"included"`
		Errors   []json.RawMessage `json:"errors"`
	}
	social := "urn:li:fsd_socialDetail:(" + activityURN + "," + activityURN + ",urn:li:highlightedReply:-)"
	query := fmt.Sprintf("includeWebMetadata=true&variables=(count:%d,numReplies:3,socialDetailUrn:%s,sortOrder:RELEVANCE,start:%d)&queryId=voyagerSocialDashComments.afec6d88d7810d45548797a8dac4fb87", count, url.QueryEscape(social), start)
	_, err := c.newAuthedRequest(http.MethodGet, linkedInVoyagerGraphQLURL).WithRawQuery(query).WithCSRF().WithXLIHeaders().WithHeader("accept", contentTypeJSONLinkedInNormalized).Do(ctx, &response)
	if err != nil {
		return nil, err
	}
	if len(response.Errors) > 0 || response.Data == nil {
		return nil, errors.New("LinkedIn comments query failed or returned an unexpected response")
	}
	result := &PostComments{Elements: []json.RawMessage{}, Included: response.Included, Paging: response.Data}
	for _, item := range response.Included {
		var fields map[string]json.RawMessage
		if json.Unmarshal(item, &fields) == nil && fields["commentary"] != nil && fields["commenter"] != nil {
			result.Elements = append(result.Elements, item)
		}
	}
	return result, nil
}

// GetMyPosts returns the current member's feed response, including post activity URNs.
func (c *Client) GetMyPosts(ctx context.Context, start, count int) (json.RawMessage, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	if start < 0 || count < 1 || count > 50 {
		return nil, errors.New("invalid start or count")
	}
	if c.userEntityURN.IsEmpty() {
		return nil, errors.New("current profile URN is missing")
	}
	var result json.RawMessage
	_, err := c.newAuthedRequest(http.MethodGet, "https://www.linkedin.com/voyager/api/identity/profileUpdatesV2").WithQueryParam("q", "memberShareFeed").WithQueryParam("moduleKey", "member-shares:phone").WithQueryParam("profileUrn", c.userEntityURN.AsFsdProfile().String()).WithQueryParam("includeLongTermHistory", "true").WithQueryParam("start", strconv.Itoa(start)).WithQueryParam("count", strconv.Itoa(count)).WithCSRF().WithXLIHeaders().WithHeader("accept", contentTypeJSONLinkedInNormalized).Do(ctx, &result)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (c *Client) UploadPostMedia(ctx context.Context, category, filename, mime string, size int, r io.Reader) (*PostMedia, error) {
	if category != "IMAGE" && category != "VIDEO" {
		return nil, errors.New("post media category must be IMAGE or VIDEO")
	}
	kind := MediaUploadType("IMAGE_SHARING")
	if category == "VIDEO" {
		kind = MediaUploadType("VIDEO_SHARING")
	}
	var meta struct {
		Data struct {
			Value struct {
				URN     URN               `json:"urn"`
				URL     string            `json:"singleUploadUrl"`
				Type    string            `json:"type"`
				Recipes json.RawMessage   `json:"recipes"`
				Headers map[string]string `json:"singleUploadHeaders"`
			} `json:"value"`
		} `json:"data"`
	}
	_, err := c.newAuthedRequest(http.MethodPost, linkedInVoyagerMediaUploadMetadataURL).WithQueryParam("action", "upload").WithCSRF().WithXLIHeaders().WithHeader("accept", contentTypeJSONLinkedInNormalized).WithContentType(contentTypeJSONPlaintextUTF8).WithJSONPayload(UploadMediaMetadataPayload{MediaUploadType: kind, FileSize: size, Filename: filename}).Do(ctx, &meta)
	if err != nil {
		return nil, err
	}
	v := meta.Data.Value
	if v.URN.IsEmpty() || v.URL == "" || (v.Type != "" && v.Type != "SINGLE") {
		return nil, errors.New("LinkedIn did not provide a single-part upload")
	}
	request := c.newAuthedRequest(http.MethodPut, v.URL).WithCSRF().WithoutSessionCheck().WithHeader("content-length", strconv.Itoa(size)).WithContentType(mime).WithBody(r)
	for key, value := range v.Headers {
		request.WithHeader(key, value)
	}
	_, err = request.Do(ctx, nil)
	if err != nil {
		return nil, err
	}
	return &PostMedia{URN: v.URN, Recipes: v.Recipes}, nil
}

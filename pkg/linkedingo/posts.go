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
	"strconv"
	"strings"
)

const DefaultCreatePostQueryID = "voyagerContentcreationDashShares.279996efa5064c01775d5aff003d9377"

var ErrPostOutcomeUnknown = errors.New("post request outcome is unknown; check LinkedIn before retrying")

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
	SortOrder        string            `json:"sort_order"`
	NextStart        *int              `json:"next_start,omitempty"`
	NextCursor       string            `json:"next_cursor,omitempty"`
	PaginationStatus string            `json:"pagination_status,omitempty"`
	Elements         []json.RawMessage `json:"elements"`
	Paging           json.RawMessage   `json:"paging,omitempty"`
	Included         []json.RawMessage `json:"included,omitempty"`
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
	resp, err := request.DoRaw(ctx)
	if err != nil {
		if errors.Is(err, ErrWriteOutcomeUnknown) {
			return nil, nil, fmt.Errorf("%w: %w", ErrPostOutcomeUnknown, err)
		}
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil || len(body) > 2<<20 {
		return resp, nil, fmt.Errorf("%w: response read failed", ErrPostOutcomeUnknown)
	}
	if resp.StatusCode >= 300 {
		if resp.StatusCode >= 500 {
			return resp, nil, fmt.Errorf("%w: %w", ErrPostOutcomeUnknown, &ResponseError{StatusCode: resp.StatusCode})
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
	resp, body, err := c.postOnce(ctx, request)
	if err != nil {
		return nil, err
	}
	return parsePostReceipt(body, resp.Header.Get("X-Restli-Id"))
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
	thread, _, ok := CommentThread(commentURN)
	if !ok || strings.TrimSpace(text) == "" {
		return nil, errors.New("valid comment URN and reply text are required")
	}
	return c.createCommentOnThread(ctx, thread, text)
}

func (c *Client) createCommentOnThread(ctx context.Context, activityURN, text string) (*PostCommentResult, error) {
	u := "https://www.linkedin.com/voyager/api/voyagerSocialDashNormComments"
	request := c.newAuthedRequest(http.MethodPost, u).WithQueryParam("decorationId", "com.linkedin.voyager.dash.deco.social.NormComment-43").WithCSRF().WithXLIHeaders().WithHeader("accept", contentTypeJSON).WithContentType(contentTypeJSONPlaintextUTF8).WithJSONPayload(map[string]any{"commentary": map[string]any{"text": text, "attributesV2": []any{}, "$type": "com.linkedin.voyager.dash.common.text.TextViewModel"}, "threadUrn": activityURN})
	resp, body, err := c.postOnce(ctx, request)
	if err != nil {
		return nil, err
	}
	return parseCommentReceipt(body, resp.Header.Get("X-Restli-Id"), activityURN)
}
func (c *Client) GetPostComments(ctx context.Context, activityURN string, start, count int) (*PostComments, error) {
	return c.GetPostCommentsPage(ctx, activityURN, start, count, "")
}

func (c *Client) GetPostCommentsPage(ctx context.Context, activityURN string, start, count int, cursor string) (*PostComments, error) {
	return c.GetPostCommentsPageWithSort(ctx, activityURN, start, count, cursor, "")
}

const (
	CommentsByRelevance = "RELEVANCE"
	CommentsByTime      = "REVERSE_CHRONOLOGICAL"
)

// GetPostCommentsPageWithSort returns the effective sort order for the next page.
// An implicit first-page query can recover a filtered, empty relevance ranking.
// Never try another ordering for an explicit sort, a cursor or a partial page.
func (c *Client) GetPostCommentsPageWithSort(ctx context.Context, activityURN string, start, count int, cursor, order string) (*PostComments, error) {
	auto := order == "" && start == 0 && cursor == ""
	if order == "" {
		order = CommentsByRelevance
	}
	if order != CommentsByRelevance && order != CommentsByTime {
		return nil, errors.New("unsupported comment sort order")
	}
	if c == nil {
		return nil, ErrClientIsNil
	}
	if !validateActivityURN(activityURN) || start < 0 || count < 1 || count > 100 {
		return nil, errors.New("valid activity URN, start and count are required")
	}
	var raw json.RawMessage
	pagination := ""
	if cursor != "" {
		pagination = ",paginationToken:" + url.QueryEscape(cursor)
	}
	social := "urn:li:fsd_socialDetail:(" + activityURN + "," + activityURN + ",urn:li:highlightedReply:-)"
	query := fmt.Sprintf("includeWebMetadata=true&variables=(count:%d,numReplies:3,socialDetailUrn:%s,sortOrder:%s,start:%d%s)&queryId=voyagerSocialDashComments.afec6d88d7810d45548797a8dac4fb87", count, url.QueryEscape(social), order, start, pagination)
	_, err := c.newAuthedRequest(http.MethodGet, linkedInVoyagerGraphQLURL).WithRawQuery(query).WithCSRF().WithXLIHeaders().WithHeader("accept", contentTypeJSONLinkedInNormalized).Do(ctx, &raw)
	if err != nil {
		return nil, err
	}
	var response struct {
		Data     json.RawMessage   `json:"data"`
		Included []json.RawMessage `json:"included"`
	}
	if err = json.Unmarshal(raw, &response); err != nil {
		return nil, err
	}
	result := &PostComments{SortOrder: order, Elements: []json.RawMessage{}, Included: response.Included, Paging: response.Data}
	page, err := readCollection(raw, "socialDashComments")
	if err != nil {
		// Compatibility for old responses with only an included pool and no collection.
		if !errors.Is(err, ErrMissingGraphQLData) || string(response.Data) != "{}" {
			return nil, err
		}
		for _, item := range response.Included {
			var fields voyagerObject
			if json.Unmarshal(item, &fields) == nil && fields["commentary"] != nil && fields["commenter"] != nil && fields["parentComment"] == nil && fields["*parentComment"] == nil {
				result.Elements = append(result.Elements, item)
			}
		}
		if len(result.Elements) == 0 {
			return nil, err
		}
		result.PaginationStatus = "unconfirmed"
		return result, nil
	}
	result.Elements, err = page.resolve(entityIndex(response.Included))
	if err != nil {
		return nil, err
	}
	result.NextCursor, result.PaginationStatus = page.pagination(cursor)
	// The token may identify the result set, while start advances within it.
	// Only trust offsets when the upstream response confirms the requested page.
	offset, total := page.Paging.Start, page.Paging.Total
	if offset != nil && *offset != start {
		result.NextCursor, result.PaginationStatus = "", "stalled"
	} else if offset != nil && total != nil && *total >= 0 {
		n := len(result.Elements)
		switch {
		case n == 0 && start < *total:
			result.NextCursor, result.PaginationStatus = "", "unconfirmed"
			if auto {
				alternative, err := c.GetPostCommentsPageWithSort(ctx, activityURN, 0, count, "", CommentsByTime)
				if err != nil {
					return nil, err
				}
				if len(alternative.Elements) > 0 {
					return alternative, nil
				}
			}
		case n == 0 || n == *total-start:
			result.NextCursor, result.PaginationStatus = "", "complete"
		case n < *total-start:
			next := start + n
			result.NextStart, result.NextCursor, result.PaginationStatus = &next, page.Metadata.Token, ""
		default:
			result.NextCursor, result.PaginationStatus = "", "unconfirmed"
		}
	}
	return result, nil
}

// GetMyPosts returns the current member's feed response, including post activity URNs.
func (c *Client) GetMyPosts(ctx context.Context, start, count int) (json.RawMessage, error) {
	return c.GetMyPostsPage(ctx, start, count, "", 0)
}

func (c *Client) GetMyPostsPage(ctx context.Context, start, count int, cursor string, queryAfterTime int64) (json.RawMessage, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	if start < 0 || count < 1 || count > 50 || queryAfterTime < 0 {
		return nil, errors.New("invalid start or count")
	}
	if c.userEntityURN.IsEmpty() {
		return nil, errors.New("current profile URN is missing")
	}
	var result json.RawMessage
	req := c.newAuthedRequest(http.MethodGet, "https://www.linkedin.com/voyager/api/identity/profileUpdatesV2").WithQueryParam("q", "memberShareFeed").WithQueryParam("moduleKey", "member-shares:phone").WithQueryParam("profileUrn", c.userEntityURN.AsFsdProfile().String()).WithQueryParam("includeLongTermHistory", "true").WithQueryParam("start", strconv.Itoa(start)).WithQueryParam("count", strconv.Itoa(count)).WithCSRF().WithXLIHeaders().WithHeader("accept", contentTypeJSONLinkedInNormalized)
	if cursor != "" {
		req.WithQueryParam("paginationToken", cursor)
	}
	if queryAfterTime > 0 {
		req.WithQueryParam("queryAfterTime", strconv.FormatInt(queryAfterTime, 10))
	}
	if _, err := req.Do(ctx, &result); err != nil {
		return nil, err
	}
	page, err := readCollection(result, "feedDashProfileUpdates")
	if err != nil {
		return nil, err
	}
	next, status := page.pagination(cursor)
	var fields voyagerObject
	if err = json.Unmarshal(result, &fields); err != nil {
		return nil, err
	}
	if refs := page.postReferences(fields["included"]); len(refs) > 0 {
		fields["post_refs"], _ = json.Marshal(refs)
	}
	if next != "" {
		fields["next_cursor"], _ = json.Marshal(next)
	}
	if status != "" {
		fields["pagination_status"], _ = json.Marshal(status)
	}
	if after, err := page.Metadata.QueryAfterTime.Int64(); err == nil && after > 0 {
		fields["query_after_time"], _ = json.Marshal(after)
	}
	return json.Marshal(fields)
}

func (c *Client) UploadPostMedia(ctx context.Context, category, filename, mime string, size int, r io.Reader) (*PostMedia, error) {
	if category != "IMAGE" && category != "VIDEO" {
		return nil, errors.New("post media category must be IMAGE or VIDEO")
	}
	kind := MediaUploadType("IMAGE_SHARING")
	if category == "VIDEO" {
		kind = MediaUploadType("VIDEO_SHARING")
	}
	meta, err := c.uploadMedia(ctx, kind, filename, mime, size, r)
	if err != nil {
		return nil, err
	}
	return &PostMedia{URN: meta.URN, Recipes: meta.Recipes}, nil
}

// Match shares to activities only through the metadata of this page's rows.
// Their numeric IDs are independent. Other included records may be reshares.
func (p *voyagerCollection) postReferences(raw json.RawMessage) []CreatePostResult {
	items := p.Elements
	if p.Refs != nil {
		var included []json.RawMessage
		if json.Unmarshal(raw, &included) != nil {
			return nil
		}
		index := entityIndex(included)
		items = make([]json.RawMessage, 0, len(p.Refs))
		for _, ref := range p.Refs {
			items = append(items, index[ref])
		}
	}
	var refs []CreatePostResult
	for _, item := range items {
		var post struct {
			Metadata struct {
				Activity string `json:"urn"`
				Share    string `json:"shareUrn"`
			} `json:"updateMetadata"`
		}
		if json.Unmarshal(item, &post) != nil {
			continue
		}
		m := post.Metadata
		if validateActivityURN(m.Activity) && postURNPattern.MatchString(m.Share) && !validateActivityURN(m.Share) {
			refs = append(refs, CreatePostResult{PostURN: m.Share, ActivityURN: m.Activity})
		}
	}
	return refs
}

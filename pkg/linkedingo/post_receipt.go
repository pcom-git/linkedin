package linkedingo

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var decimalCommentID = regexp.MustCompile(`^[0-9]+$`)
var postURNPattern = regexp.MustCompile(`^urn:li:(share|ugcPost|activity):[0-9]+$`)
var commentURNPattern = regexp.MustCompile(`^urn:li:comment:\((?:urn:li:)?activity:([0-9]+),([0-9]+)\)$`)
var fsdCommentURNPattern = regexp.MustCompile(`^urn:li:fsd_comment:\(([0-9]+),urn:li:activity:([0-9]+)\)$`)

// CommentThread converts a creation receipt to the Voyager thread format.
// IDs are opaque decimal strings and may exceed the precision of JSON numbers.
func CommentThread(value string) (thread, activity string, ok bool) {
	var postID, commentID string
	if m := commentURNPattern.FindStringSubmatch(value); m != nil {
		postID, commentID = m[1], m[2]
	} else if m := fsdCommentURNPattern.FindStringSubmatch(value); m != nil {
		postID, commentID = m[2], m[1]
	} else {
		return "", "", false
	}
	return "urn:li:comment:(activity:" + postID + "," + commentID + ")", "urn:li:activity:" + postID, true
}

func receiptString(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}

// GraphQL may reject publication inside HTTP 200. Only expose an unambiguous
// error status, never the upstream message or arbitrary extension fields.
func postRejection(list []json.RawMessage) error {
	var status int
	for _, raw := range list {
		var item struct {
			Extensions struct {
				Status int `json:"status"`
			} `json:"extensions"`
		}
		if json.Unmarshal(raw, &item) != nil {
			return errVoyagerRejected
		}
		code := item.Extensions.Status
		if code < http.StatusBadRequest || code > 599 || (status != 0 && status != code) {
			return errVoyagerRejected
		}
		status = code
	}
	err := fmt.Errorf("%w: %w", errVoyagerRejected, &ResponseError{StatusCode: status})
	if status >= http.StatusInternalServerError {
		// As with a direct 5xx, the write may have taken effect.
		return fmt.Errorf("%w: %w", ErrPostOutcomeUnknown, err)
	}
	return err
}

func parsePostReceipt(body []byte, header string) (*CreatePostResult, error) {
	result := &CreatePostResult{}
	add := func(value string) {
		urn := strings.TrimPrefix(value, "urn:li:fsd_share:")
		if urn != value && decimalCommentID.MatchString(urn) {
			urn = "urn:li:share:" + urn
		}
		if !postURNPattern.MatchString(urn) {
			return
		}
		if result.PostURN == "" {
			result.PostURN = urn
		}
		if result.ActivityURN == "" && validateActivityURN(urn) {
			result.ActivityURN = urn
		}
	}
	if len(bytes.TrimSpace(body)) > 0 {
		fields, err := unwrapVoyagerWithErrors(body, postRejection)
		// GraphQL actions can put the operation under value.data. Only
		// accept a receipt from this action, never an unrelated value.
		if value := fields["value"]; err == nil && value != nil {
			fields, err = unwrapVoyagerWithErrors(value, postRejection)
			if err == nil && fields["createContentcreationDashShares"] == nil {
				return nil, ErrPostOutcomeUnknown
			}
		}
		if create := fields["createContentcreationDashShares"]; err == nil && create != nil {
			fields, err = unwrapVoyagerWithErrors(create, postRejection)
		}
		if errors.Is(err, errVoyagerRejected) {
			return nil, err
		}
		if err != nil {
			return nil, ErrPostOutcomeUnknown
		}
		var entity struct {
			Status struct {
				Lifecycle struct {
					Published   json.RawMessage `json:"PublishedState"`
					Unpublished json.RawMessage `json:"UnpublishedState"`
				} `json:"lifecycleState"`
			} `json:"status"`
		}
		if json.Unmarshal(fields["entity"], &entity) == nil {
			state := entity.Status.Lifecycle
			if len(state.Unpublished) > 0 && string(state.Unpublished) != "null" && (len(state.Published) == 0 || string(state.Published) == "null") {
				// An assigned share ID alone cannot confirm publication.
				return nil, ErrPostOutcomeUnknown
			}
		}
		// A compound resourceKey may accompany a usable shareUrn or *entity.
		for _, key := range []string{"resourceKey", "shareUrn", "*entity", "entityUrn", "activityUrn", "entity"} {
			add(receiptString(fields[key]))
			var nested voyagerObject
			if json.Unmarshal(fields[key], &nested) == nil {
				for _, field := range []string{"shareUrn", "entityUrn", "activityUrn", "urn"} {
					add(receiptString(nested[field]))
				}
			}
		}
	}
	decoded, _ := url.PathUnescape(header)
	add(decoded)
	if result.PostURN == "" {
		return nil, ErrPostOutcomeUnknown
	}
	return result, nil
}

func parseCommentReceipt(body []byte, header, parent string) (*PostCommentResult, error) {
	expected := parent
	if _, activity, ok := CommentThread(parent); ok {
		expected = activity
	}
	id, _ := url.PathUnescape(header)
	var fields voyagerObject
	if len(bytes.TrimSpace(body)) != 0 {
		var err error
		fields, err = unwrapVoyager(body)
		if errors.Is(err, errVoyagerRejected) {
			return nil, err
		}
		if err != nil {
			return nil, ErrPostOutcomeUnknown
		}
	} else {
		body = nil
	}
	result := &PostCommentResult{Data: body}
	for _, value := range []string{id, receiptString(fields["entityUrn"]), receiptString(fields["commentUrn"]), receiptString(fields["*entity"])} {
		if _, activity, ok := CommentThread(value); ok {
			if expected != activity {
				return nil, ErrPostOutcomeUnknown
			}
			result.CommentURN = value
			break
		}
	}
	// A numeric Rest.li ID has no activity component. Use only the activity
	// already verified from this request, never a different included record.
	if result.CommentURN == "" && decimalCommentID.MatchString(id) && validateActivityURN(expected) {
		result.CommentURN = "urn:li:comment:(" + strings.TrimPrefix(expected, "urn:li:") + "," + id + ")"
	}
	if result.CommentURN == "" {
		// Older Voyager responses sometimes acknowledge a write without a reusable ID.
		result.CommentURN = id
		if result.CommentURN == "" {
			result.CommentURN = receiptString(fields["entityUrn"])
		}
	}
	return result, nil
}

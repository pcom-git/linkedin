package linkedingo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"
)

// SendConnectionInvitation sends a single connection request. Its outcome may
// be unknown after a transport failure; the request is never retried.
func (c *Client) SendConnectionInvitation(ctx context.Context, target URN, message string) error {
	if c == nil {
		return ErrClientIsNil
	}
	if target.prefix != "urn:li:fsd_profile" || !blockedMemberIdentifierPattern.MatchString(target.ID()) {
		return errors.New("invalid profile URN")
	}
	if utf8.RuneCountInString(message) > 300 {
		return errors.New("invitation message exceeds 300 characters")
	}
	payload := map[string]any{"invitee": map[string]any{"inviteeUnion": map[string]any{"memberProfile": target.String()}}}
	if strings.TrimSpace(message) != "" {
		payload["customMessage"] = message
	}
	req := c.newAuthedRequest(http.MethodPost, "https://www.linkedin.com/voyager/api/voyagerRelationshipsDashMemberRelationships").WithQueryParam("action", "verifyQuotaAndCreateV2").WithQueryParam("decorationId", "com.linkedin.voyager.dash.deco.relationships.InvitationCreationResultWithInvitee-2").WithCSRF().WithXLIHeaders().WithHeader("accept", contentTypeJSONLinkedInNormalized).WithContentType(contentTypeJSONPlaintextUTF8).WithJSONPayload(payload)
	_, body, err := c.postOnce(ctx, req)
	if err != nil {
		return err
	}
	if len(body) > 0 && !json.Valid(body) {
		return ErrPostOutcomeUnknown
	}
	return nil
}

// GetConnectionStatus checks an explicit relationship field for the requested member.
// Unknown means LinkedIn did not supply a usable relationship, not rejection.
func (c *Client) GetConnectionStatus(ctx context.Context, target URN) (string, error) {
	if c == nil {
		return "", ErrClientIsNil
	}
	if target.prefix != "urn:li:fsd_profile" || !blockedMemberIdentifierPattern.MatchString(target.ID()) {
		return "", errors.New("invalid profile URN")
	}
	var resp struct {
		Elements []json.RawMessage `json:"elements"`
		Included []json.RawMessage `json:"included"`
	}
	_, err := c.newAuthedRequest(http.MethodGet, "https://www.linkedin.com/voyager/api/identity/dash/profiles").WithQueryParam("q", "memberIdentity").WithQueryParam("memberIdentity", target.ID()).WithQueryParam("decorationId", "com.linkedin.voyager.dash.deco.identity.profile.WebTopCardCore-19").WithCSRF().WithXLIHeaders().WithHeader("accept", contentTypeJSONLinkedInNormalized).Do(ctx, &resp)
	if err != nil {
		return "", err
	}
	if len(resp.Elements) != 1 {
		return "", errors.New("profile not found or ambiguous")
	}
	var profile struct {
		EntityURN       string          `json:"entityUrn"`
		Relationship    json.RawMessage `json:"memberRelationship"`
		RelationshipRef string          `json:"*memberRelationship"`
	}
	if json.Unmarshal(resp.Elements[0], &profile) != nil || profile.EntityURN != target.String() {
		return "", errors.New("profile response does not match requested member")
	}
	rel := profile.Relationship
	if profile.RelationshipRef != "" {
		for _, item := range resp.Included {
			var ref struct {
				EntityURN string `json:"entityUrn"`
			}
			if json.Unmarshal(item, &ref) == nil && ref.EntityURN == profile.RelationshipRef {
				rel = item
				break
			}
		}
	}
	var relationship struct {
		MemberDistance string `json:"memberDistance"`
		Distance       string `json:"distance"`
	}
	if len(rel) == 0 || json.Unmarshal(rel, &relationship) != nil {
		return "unknown", nil
	}
	distance := relationship.MemberDistance
	if distance == "" {
		distance = relationship.Distance
	}
	switch distance {
	case "DISTANCE_1", "FIRST_DEGREE":
		return "connected", nil
	case "DISTANCE_2", "DISTANCE_3", "OUT_OF_NETWORK", "SECOND_DEGREE", "THIRD_DEGREE":
		return "not_connected", nil
	case "":
		return "unknown", nil
	default:
		return "unknown", fmt.Errorf("unsupported LinkedIn relationship value")
	}
}

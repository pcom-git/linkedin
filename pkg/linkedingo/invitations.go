package linkedingo

import (
	"context"
	"encoding/json"
	"errors"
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
	if len(body) > 0 {
		if _, err := unwrapVoyager(body); err != nil {
			if errors.Is(err, errVoyagerRejected) {
				return err
			}
			return ErrPostOutcomeUnknown
		}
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
	var raw json.RawMessage
	_, err := c.newAuthedRequest(http.MethodGet, "https://www.linkedin.com/voyager/api/identity/dash/profiles").WithQueryParam("q", "memberIdentity").WithQueryParam("memberIdentity", target.ID()).WithQueryParam("decorationId", "com.linkedin.voyager.dash.deco.identity.profile.WebTopCardCore-19").WithCSRF().WithXLIHeaders().WithHeader("accept", contentTypeJSONLinkedInNormalized).Do(ctx, &raw)
	if err != nil {
		var upstream *ResponseError
		if errors.As(err, &upstream) && upstream.StatusCode == http.StatusNotFound {
			return c.recentConnectionStatus(ctx, target)
		}
		return "", err
	}
	page, err := readCollection(raw, "")
	if err != nil {
		return "", err
	}
	var resp struct {
		Included []json.RawMessage `json:"included"`
	}
	if err = json.Unmarshal(raw, &resp); err != nil {
		return "", err
	}
	index := entityIndex(resp.Included)
	elements, err := page.resolve(index)
	if err != nil {
		return "", err
	}
	if len(elements) != 1 {
		return "", errors.New("profile not found or ambiguous")
	}
	var profile struct {
		EntityURN       string          `json:"entityUrn"`
		Relationship    json.RawMessage `json:"memberRelationship"`
		RelationshipRef string          `json:"*memberRelationship"`
	}
	if json.Unmarshal(elements[0], &profile) != nil || profile.EntityURN != target.String() {
		return "", errors.New("profile response does not match requested member")
	}
	rel := profile.Relationship
	if profile.RelationshipRef != "" {
		rel = index[profile.RelationshipRef]
	}
	var relationship struct {
		MemberDistance string `json:"memberDistance"`
		Distance       string `json:"distance"`
	}
	if len(rel) == 0 || json.Unmarshal(rel, &relationship) != nil {
		return c.recentConnectionStatus(ctx, target)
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
	default:
		// New distance values are not evidence of a first-degree connection.
		return c.recentConnectionStatus(ctx, target)
	}
}

// Look at one page only when a profile is unavailable or inconclusive.
// A matching ID confirms a first-degree connection. Absence proves nothing.
func (c *Client) recentConnectionStatus(ctx context.Context, target URN) (string, error) {
	recent, err := c.GetConnections(ctx, 0, 100)
	if err != nil {
		return "", err
	}
	for _, row := range recent.Elements {
		if row.RecipientURN == target.String() {
			return "connected", nil
		}
	}
	return "unknown", nil
}

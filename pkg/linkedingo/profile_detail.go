package linkedingo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
)

var publicIdentifierPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,199}$`)

// GetUserProfileByURN returns visible profile fields for exactly one member.
func (c *Client) GetUserProfileByURN(ctx context.Context, profile URN) (json.RawMessage, error) {
	if profile.prefix != "urn:li:fsd_profile" || !blockedMemberIdentifierPattern.MatchString(profile.ID()) {
		return nil, errors.New("invalid profile URN")
	}
	return c.lookupProfile(ctx, profile.ID(), profile)
}

// GetUserProfileByPublicID resolves a public slug using the same session and
// rejection handling as URN lookups. Never choose an unrelated included record.
func (c *Client) GetUserProfileByPublicID(ctx context.Context, id string) (json.RawMessage, error) {
	if !publicIdentifierPattern.MatchString(id) {
		return nil, errors.New("invalid public identifier")
	}
	return c.lookupProfile(ctx, id, URN{})
}

func (c *Client) lookupProfile(ctx context.Context, id string, expected URN) (json.RawMessage, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	var raw json.RawMessage
	_, err := c.newAuthedRequest(http.MethodGet, "https://www.linkedin.com/voyager/api/identity/dash/profiles").
		WithQueryParam("q", "memberIdentity").WithQueryParam("memberIdentity", id).
		WithQueryParam("decorationId", "com.linkedin.voyager.dash.deco.identity.profile.FullProfileWithEntities-35").
		WithHeader("Accept", "application/json").WithHeader("X-Restli-Protocol-Version", "2.0.0").
		WithCSRF().Do(ctx, &raw)
	if err != nil {
		return nil, err
	}
	page, err := readCollection(raw, "")
	if err != nil {
		return nil, err
	}
	var data struct {
		Included []json.RawMessage `json:"included"`
	}
	if page.Refs != nil {
		if err = json.Unmarshal(raw, &data); err != nil {
			return nil, err
		}
	}
	rows, err := page.resolve(entityIndex(data.Included))
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, errors.New("profile not found or ambiguous")
	}
	var identity struct {
		EntityURN        URN    `json:"entityUrn"`
		PublicIdentifier string `json:"publicIdentifier"`
	}
	if json.Unmarshal(rows[0], &identity) != nil || identity.EntityURN.prefix != "urn:li:fsd_profile" || !blockedMemberIdentifierPattern.MatchString(identity.EntityURN.ID()) ||
		(!expected.IsEmpty() && identity.EntityURN != expected) ||
		(expected.IsEmpty() && !strings.EqualFold(identity.PublicIdentifier, id)) {
		return nil, errors.New("profile response does not match requested member")
	}
	return rows[0], nil
}

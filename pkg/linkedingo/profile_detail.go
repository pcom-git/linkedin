package linkedingo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

// GetUserProfileByURN returns the visible profile fields for a LinkedIn member.
func (c *Client) GetUserProfileByURN(ctx context.Context, profile URN) (json.RawMessage, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	if profile.prefix != "urn:li:fsd_profile" || !blockedMemberIdentifierPattern.MatchString(profile.ID()) {
		return nil, errors.New("invalid profile URN")
	}
	var response struct {
		Elements []json.RawMessage `json:"elements"`
	}
	_, err := c.newAuthedRequest(http.MethodGet, "https://www.linkedin.com/voyager/api/identity/dash/profiles").WithQueryParam("q", "memberIdentity").WithQueryParam("memberIdentity", profile.ID()).WithQueryParam("decorationId", "com.linkedin.voyager.dash.deco.identity.profile.FullProfileWithEntities-35").WithHeader("Accept", "application/json").WithHeader("X-Restli-Protocol-Version", "2.0.0").WithCSRF().Do(ctx, &response)
	if err != nil {
		return nil, err
	}
	if len(response.Elements) != 1 {
		return nil, errors.New("profile not found or ambiguous")
	}
	var identity struct {
		EntityURN URN `json:"entityUrn"`
	}
	if json.Unmarshal(response.Elements[0], &identity) != nil || identity.EntityURN != profile {
		return nil, errors.New("profile response does not match requested member")
	}
	return response.Elements[0], nil
}

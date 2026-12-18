package linkedingo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type Connection struct {
	RecipientURN      string `json:"recipient_urn"`
	FirstName         string `json:"first_name,omitempty"`
	LastName          string `json:"last_name,omitempty"`
	Headline          string `json:"headline,omitempty"`
	PublicIdentifier  string `json:"public_identifier,omitempty"`
	ProfileURL        string `json:"profile_url,omitempty"`
	ProfilePictureURL string `json:"profile_picture_url,omitempty"`
	ConnectedAt       int64  `json:"connected_at,omitempty"`
}
type ConnectionsPage struct {
	Elements  []Connection `json:"elements"`
	Start     int          `json:"start"`
	Count     int          `json:"count"`
	Total     *int         `json:"total,omitempty"`
	HasMore   bool         `json:"has_more"`
	NextStart int          `json:"next_start"`
}

func textValue(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var v struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.Text
}

// GetConnections retrieves one page of the current member's first-degree connections.
func (c *Client) GetConnections(ctx context.Context, start, count int) (*ConnectionsPage, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	if start < 0 || count < 1 || count > 100 {
		return nil, errors.New("invalid pagination")
	}
	var raw json.RawMessage
	var body struct {
		Data struct {
			Refs     []string          `json:"*elements"`
			Elements []json.RawMessage `json:"elements"`
			Paging   struct {
				Start *int `json:"start"`
				Count *int `json:"count"`
				Total *int `json:"total"`
			} `json:"paging"`
		} `json:"data"`
		Included []json.RawMessage `json:"included"`
	}
	_, err := c.newAuthedRequest(http.MethodGet, "https://www.linkedin.com/voyager/api/relationships/dash/connections").WithQueryParam("q", "search").WithQueryParam("sortType", "RECENTLY_ADDED").WithQueryParam("decorationId", "com.linkedin.voyager.dash.deco.web.mynetwork.ConnectionListWithProfile-16").WithQueryParam("start", strconv.Itoa(start)).WithQueryParam("count", strconv.Itoa(count)).WithCSRF().WithXLIHeaders().WithHeader("accept", contentTypeJSONLinkedInNormalized).Do(ctx, &raw)
	if err != nil {
		return nil, err
	}
	if _, err = unwrapVoyager(raw); err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	if body.Data.Refs == nil && body.Data.Elements == nil {
		return nil, errors.New("LinkedIn connections response missing elements")
	}
	byID := entityIndex(body.Included)
	items := body.Data.Elements
	if body.Data.Refs != nil {
		items = make([]json.RawMessage, 0, len(body.Data.Refs))
		for _, ref := range body.Data.Refs {
			item, ok := byID[ref]
			if !ok {
				return nil, errors.New("LinkedIn connections response missing connection record")
			}
			items = append(items, item)
		}
	}
	page := &ConnectionsPage{Elements: make([]Connection, 0, len(items)), Start: start, Count: count, Total: body.Data.Paging.Total}
	if body.Data.Paging.Start != nil {
		page.Start = *body.Data.Paging.Start
	}
	if body.Data.Paging.Count != nil {
		page.Count = *body.Data.Paging.Count
	}
	for _, item := range items {
		var entry struct {
			ConnectedMember string          `json:"connectedMember"`
			ProfileRef      string          `json:"*connectedMemberResolutionResult"`
			Profile         json.RawMessage `json:"connectedMemberResolutionResult"`
			CreatedAt       int64           `json:"createdAt"`
		}
		if json.Unmarshal(item, &entry) != nil {
			return nil, errors.New("invalid connection record")
		}
		// RECENTLY_ADDED can return only the member URN. An absent optional
		// decoration does not mean the connection is missing. Resolve it from
		// this page only, without issuing a separate profile request per row.
		ref := entry.ProfileRef
		if ref == "" {
			ref = entry.ConnectedMember
		}
		profile := entry.Profile
		if ref != "" && byID[ref] != nil {
			profile = byID[ref]
		}
		var member struct {
			EntityURN        string                `json:"entityUrn"`
			FirstName        json.RawMessage       `json:"firstName"`
			LastName         json.RawMessage       `json:"lastName"`
			Headline         json.RawMessage       `json:"headline"`
			PublicIdentifier string                `json:"publicIdentifier"`
			ProfilePicture   *searchProfilePicture `json:"profilePicture"`
		}
		if len(profile) > 0 {
			if json.Unmarshal(profile, &member) != nil {
				return nil, errors.New("invalid connection profile")
			}
		}
		if member.EntityURN == "" {
			member.EntityURN = ref
		}
		if (ref != "" && member.EntityURN != ref) || (entry.ConnectedMember != "" && member.EntityURN != entry.ConnectedMember) {
			return nil, errors.New("connection member and profile do not match")
		}
		if !strings.HasPrefix(member.EntityURN, "urn:li:fsd_profile:") || !blockedMemberIdentifierPattern.MatchString(strings.TrimPrefix(member.EntityURN, "urn:li:fsd_profile:")) {
			return nil, errors.New("connection profile URN missing or invalid")
		}
		row := Connection{RecipientURN: member.EntityURN, FirstName: textValue(member.FirstName), LastName: textValue(member.LastName), Headline: textValue(member.Headline), PublicIdentifier: member.PublicIdentifier, ConnectedAt: entry.CreatedAt}
		if member.PublicIdentifier != "" {
			row.ProfileURL = "https://www.linkedin.com/in/" + url.PathEscape(member.PublicIdentifier) + "/"
		}
		if image := member.ProfilePicture.vectorImage(); image != nil {
			row.ProfilePictureURL = image.GetLargestArtifactURL()
		}
		page.Elements = append(page.Elements, row)
	}
	page.NextStart = page.Start + len(page.Elements)
	if page.Total != nil {
		page.HasMore = page.NextStart < *page.Total && len(page.Elements) > 0
	} else {
		page.HasMore = len(page.Elements) == count
	}
	return page, nil
}

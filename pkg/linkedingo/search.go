package linkedingo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/rs/zerolog"
)

const (
	searchProfileType = "com.linkedin.voyager.dash.identity.profile.Profile"
	searchCollection  = "messagingDashMessagingTypeaheadByTypeaheadKeyword"
)

type SearchResult struct {
	ProfileURN       URN
	FirstName        string
	LastName         string
	ProfilePicture   *VectorImage
	Headline         string
	PublicIdentifier string
}

type searchHit struct {
	Profile URN `json:"*profile"`
	Target  struct {
		Entity struct {
			Profile URN `json:"*profile"`
		} `json:"entity"`
	} `json:"targetEntityViewModel"`
}

type searchProfile struct {
	Type             string                `json:"$type,omitempty"`
	EntityURN        URN                   `json:"entityUrn,omitempty"`
	FirstName        string                `json:"firstName,omitempty"`
	LastName         string                `json:"lastName,omitempty"`
	ProfilePicture   *searchProfilePicture `json:"profilePicture,omitempty"`
	Headline         string                `json:"headline,omitempty"`
	PublicIdentifier string                `json:"publicIdentifier,omitempty"`
}

type searchProfilePicture struct {
	DisplayImageReferenceResolutionResult struct {
		VectorImage *VectorImage `json:"vectorImage,omitempty"`
	} `json:"displayImageReferenceResolutionResult,omitempty"`
}

func (p *searchProfilePicture) vectorImage() *VectorImage {
	if p == nil {
		return nil
	}
	return p.DisplayImageReferenceResolutionResult.VectorImage
}

// The result list is ranked. The included pool is unordered and can contain
// profiles referenced only by a group or by other decoration data.
func searchProfiles(raw json.RawMessage) ([]searchProfile, error) {
	fields, err := unwrapVoyager(raw)
	if err != nil {
		return nil, err
	}
	var response struct {
		Included []searchProfile `json:"included"`
	}
	if err = json.Unmarshal(raw, &response); err != nil {
		return nil, fmt.Errorf("failed to parse search response: %w", err)
	}
	if response.Included == nil {
		return nil, ErrMissingGraphQLData
	}
	byID := make(map[URN]searchProfile, len(response.Included))
	var order []URN
	for _, p := range response.Included {
		if p.Type != searchProfileType || p.EntityURN.prefix != "urn:li:fsd_profile" || !blockedMemberIdentifierPattern.MatchString(p.EntityURN.ID()) {
			continue
		}
		if _, exists := byID[p.EntityURN]; !exists {
			byID[p.EntityURN] = p
			order = append(order, p.EntityURN)
		}
	}

	// Only a legacy included-only response uses pool order. A present but
	// empty, invalid or rejected result page must never expose extra profiles.
	if collection, ok := fields[searchCollection]; ok {
		fields, err = unwrapVoyager(collection)
		if err != nil {
			return nil, err
		}
	}
	switch {
	case fields["*elements"] != nil:
		if json.Unmarshal(fields["*elements"], &order) != nil || order == nil {
			return nil, ErrMissingGraphQLData
		}
	case fields["elements"] != nil:
		var hits []searchHit
		if json.Unmarshal(fields["elements"], &hits) != nil || hits == nil {
			return nil, ErrMissingGraphQLData
		}
		order = order[:0]
		for _, hit := range hits {
			id := hit.Target.Entity.Profile
			if id.IsEmpty() {
				id = hit.Profile
			}
			if !id.IsEmpty() {
				order = append(order, id)
			}
		}
	case fields["included"] == nil:
		return nil, ErrMissingGraphQLData
	}

	results := make([]searchProfile, 0, len(order))
	seen := make(map[URN]bool, len(order))
	for _, id := range order {
		if seen[id] {
			continue
		}
		p, ok := byID[id]
		if !ok {
			return nil, ErrMissingGraphQLData
		}
		results = append(results, p)
		seen[id] = true
	}
	return results, nil
}

func (c *Client) Search(ctx context.Context, keywords string) ([]SearchResult, error) {
	log := zerolog.Ctx(ctx).With().Str("action", "linkedin_search").Logger()

	var raw json.RawMessage
	_, err := c.newAuthedRequest(http.MethodGet, linkedInVoyagerGraphQLURL).
		WithCSRF().
		WithXLIHeaders().
		WithRawQuery(fmt.Sprintf(
			"includeWebMetadata=true&variables=(keyword:%s,types:List(CONNECTIONS,GROUP_THREADS,PEOPLE,COWORKERS))&queryId=%s",
			strings.ReplaceAll(url.QueryEscape(keywords), "+", "%20"), graphQLQueryIDVoyagerMessagingTypeahead,
		)).
		WithHeader("accept", contentTypeJSONLinkedInNormalized).
		Do(ctx, &raw)
	if err != nil {
		return nil, err
	}

	profiles, err := searchProfiles(raw)
	if err != nil {
		return nil, err
	}
	results := make([]SearchResult, 0, len(profiles))
	for _, inc := range profiles {
		results = append(results, SearchResult{
			ProfileURN:       inc.EntityURN,
			FirstName:        inc.FirstName,
			LastName:         inc.LastName,
			ProfilePicture:   inc.ProfilePicture.vectorImage(),
			Headline:         inc.Headline,
			PublicIdentifier: inc.PublicIdentifier,
		})
	}

	log.Debug().Int("result_count", len(results)).Msg("Parsed LinkedIn search results")

	return results, nil
}

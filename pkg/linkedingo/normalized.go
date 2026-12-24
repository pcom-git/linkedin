package linkedingo

import (
	"encoding/json"
	"errors"
	"strings"
)

// Normalized responses keep related records (including replies) in the same
// pool. Only the references on the requested collection define page membership.
type voyagerCollection struct {
	Refs     []string          `json:"*elements"`
	Elements []json.RawMessage `json:"elements"`
	Metadata struct {
		Token          string      `json:"paginationToken"`
		QueryAfterTime json.Number `json:"queryAfterTime"`
	} `json:"metadata"`
	Paging struct {
		Start *int `json:"start"`
		Total *int `json:"total"`
	} `json:"paging"`
}

type voyagerObject map[string]json.RawMessage

var errVoyagerRejected = errors.New("LinkedIn returned application errors")

func unwrapVoyager(raw json.RawMessage) (voyagerObject, error) {
	return unwrapVoyagerWithErrors(raw, func([]json.RawMessage) error { return errVoyagerRejected })
}

// Only unwrap the response envelopes. Objects in included may have unrelated
// errors, URNs and collections of their own.
func unwrapVoyagerWithErrors(raw json.RawMessage, reject func([]json.RawMessage) error) (voyagerObject, error) {
	for range 3 {
		var fields voyagerObject
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			return nil, ErrMissingGraphQLData
		}
		if e := fields["errors"]; len(e) != 0 && string(e) != "null" {
			var list []json.RawMessage
			if json.Unmarshal(e, &list) != nil {
				return nil, errVoyagerRejected
			}
			if len(list) != 0 {
				return nil, reject(list)
			}
		}
		if fields["data"] == nil || fields["elements"] != nil || fields["*elements"] != nil {
			return fields, nil
		}
		raw = fields["data"]
	}
	return nil, ErrMissingGraphQLData
}

func readCollection(raw json.RawMessage, fieldPrefix string) (*voyagerCollection, error) {
	fields, err := unwrapVoyager(raw)
	if err != nil {
		return nil, err
	}
	if fields["*elements"] == nil && fields["elements"] == nil {
		var match json.RawMessage
		for key, value := range fields {
			if fieldPrefix != "" && strings.HasPrefix(key, fieldPrefix) {
				if match != nil {
					return nil, errors.New("ambiguous Voyager collection")
				}
				match = value
			}
		}
		if match == nil {
			return nil, ErrMissingGraphQLData
		}
		fields, err = unwrapVoyager(match)
		if err != nil {
			return nil, err
		}
	}
	// Keep unrelated included records and large side data out of the second decode.
	collection := voyagerObject{}
	for _, key := range []string{"elements", "*elements", "metadata", "paging"} {
		if fields[key] != nil {
			collection[key] = fields[key]
		}
	}
	raw, err = json.Marshal(collection)
	if err != nil {
		return nil, err
	}
	var page voyagerCollection
	if json.Unmarshal(raw, &page) != nil || (page.Refs == nil && page.Elements == nil) {
		return nil, ErrMissingGraphQLData
	}
	return &page, nil
}

func entityIndex(included []json.RawMessage) map[string]json.RawMessage {
	byID := make(map[string]json.RawMessage, len(included))
	for _, item := range included {
		var id struct {
			EntityURN string `json:"entityUrn"`
		}
		if json.Unmarshal(item, &id) == nil && id.EntityURN != "" {
			byID[id.EntityURN] = item
		}
	}
	return byID
}

func (p *voyagerCollection) resolve(byID map[string]json.RawMessage) ([]json.RawMessage, error) {
	if p.Refs == nil {
		return p.Elements, nil
	}
	items := make([]json.RawMessage, 0, len(p.Refs))
	for _, ref := range p.Refs {
		if byID[ref] == nil {
			return nil, errors.New("missing referenced LinkedIn entity")
		}
		items = append(items, byID[ref])
	}
	return items, nil
}

func (p *voyagerCollection) pagination(previous string) (next, status string) {
	token := p.Metadata.Token
	if previous != "" && previous == token {
		return "", "stalled"
	}
	count := len(p.Elements)
	if p.Refs != nil {
		count = len(p.Refs)
	}
	if count == 0 && (token != "" || p.Paging.Total != nil && *p.Paging.Total > 0) {
		if previous != "" {
			return "", "stalled"
		}
		return token, "unconfirmed"
	}
	return token, ""
}

// GraphQL may supply both data and errors in an HTTP 200. Do not publish a
// partial page as complete or advance a caller's synchronization token.
func (g *GraphQlResponse) UnmarshalJSON(raw []byte) error {
	type response GraphQlResponse
	var envelope struct {
		response
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return err
	}
	if len(envelope.Errors) > 0 {
		return errVoyagerRejected
	}
	*g = GraphQlResponse(envelope.response)
	return nil
}

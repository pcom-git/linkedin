// mautrix-linkedin - A Matrix-LinkedIn puppeting bridge.
// Copyright (C) 2025 Sumner Evans
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package linkedingo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/rs/zerolog"
	"go.mau.fi/util/jsontime"
)

type GraphQlResponse struct {
	Data     GraphQLData    `json:"data,omitempty"`
	Included []IncludedData `json:"included,omitempty"`
}

type GraphQLData struct {
	MessengerConversationsByCategoryQuery           *CollectionResponse[ConversationCursorMetadata, Conversation] `json:"messengerConversationsByCategoryQuery,omitempty"`
	MessengerConversationsBySyncToken               *CollectionResponse[ConversationSyncMetadata, Conversation]   `json:"messengerConversationsBySyncToken,omitempty"`
	MessengerConversationsByRecipients              *CollectionResponse[any, Conversation]                        `json:"messengerConversationsByRecipients,omitempty"`
	MessengerMessagesByAnchorTimestamp              *CollectionResponse[MessageMetadata, Message]                 `json:"messengerMessagesByAnchorTimestamp,omitempty"`
	MessengerMessagesByConversation                 *CollectionResponse[MessageMetadata, Message]                 `json:"messengerMessagesByConversation,omitempty"`
	MessengerMessagingParticipantsByMessageAndEmoji *CollectionResponse[any, MessagingParticipant]                `json:"messengerMessagingParticipantsByMessageAndEmoji,omitempty"`
}

type IncludedData struct {
	Thumbnail  *VectorImage `json:"thumbnail,omitempty"`
	Content    *Content     `json:"content,omitempty"`
	EntityURN  *URN         `json:"entityUrn,omitempty"`
	Actor      *Actor       `json:"actor,omitempty"`
	Commentary *Commentary  `json:"commentary,omitempty"`
	Type       string       `json:"$type,omitempty"`
}

type Content struct {
	ArticleComponent *ArticleComponent `json:"articleComponent,omitempty"`
	ImageComponent   *ImageComponent   `json:"imageComponent,omitempty"`
}

type ArticleComponent struct {
	LargeImage *Image `json:"largeImage,omitempty"`
}
type ImageComponent struct {
	Images []Image `json:"images,omitempty"`
}

type Image struct {
	Attributes []ImageAttribute `json:"attributes,omitempty"`
}

type ImageAttribute struct {
	DetailData *ImageDetailData `json:"detailData,omitempty"`
}

type ImageDetailData struct {
	VectorImage *VectorImage `json:"vectorImage,omitempty"`
}

type Actor struct {
	Name *TextViewModel `json:"name,omitempty"`
}

type Commentary struct {
	// Text could be plain String or TextViewModel
	Text any `json:"text,omitempty"`
}

type TextViewModel struct {
	Text string `json:"text,omitempty"`
}

// CollectionResponse represents a
// com.linkedin.restli.common.CollectionResponse object.
type CollectionResponse[M, T any] struct {
	Metadata M   `json:"metadata,omitempty"`
	Elements []T `json:"elements"`
}

// ConversationCursorMetadata represents a com.linkedin.messenger.ConversationCursorMetadata object.
type ConversationCursorMetadata struct {
	NextCursor string `json:"nextCursor,omitempty"`
}

type DeletedURN struct {
	Message      any `json:"message"`
	Conversation struct {
		EntityURN URN `json:"entityUrn"`
	} `json:"conversation"`
}

type ConversationSyncMetadata struct {
	DeletedURNs  []DeletedURN `json:"deletedUrns,omitempty"`
	NewSyncToken string       `json:"newSyncToken,omitempty"`
}

// MessageMetadata represents a com.linkedin.messenger.MessageMetadata object.
type MessageMetadata struct {
	NextCursor string `json:"nextCursor,omitempty"`
	PrevCursor string `json:"prevCursor,omitempty"`
}

// Conversation represents a com.linkedin.messenger.Conversation object
type Conversation struct {
	Title                    string                           `json:"title,omitempty"`
	EntityURN                URN                              `json:"entityUrn,omitzero"`
	LastActivityAt           jsontime.UnixMilli               `json:"lastActivityAt,omitempty"`
	LastReadAt               jsontime.UnixMilli               `json:"lastReadAt,omitempty"`
	GroupChat                bool                             `json:"groupChat,omitempty"`
	ConversationParticipants []MessagingParticipant           `json:"conversationParticipants,omitempty"`
	Read                     bool                             `json:"read,omitempty"`
	NotificationStatus       NotificationStatus               `json:"notificationStatus,omitempty"`
	Messages                 CollectionResponse[any, Message] `json:"messages,omitempty"`
	Categories               []string                         `json:"categories,omitempty"`
	State                    ConversationState                `json:"state,omitempty"`
	DisabledFeatures         []DisabledFeature                `json:"disabledFeatures,omitempty"`
	readPresent              bool
}

// Keep Read source-compatible with existing callers. Only the wire format
// needs a pointer to distinguish an explicit false from an absent/null field.
type conversationFields Conversation

type conversationJSON struct {
	conversationFields
	Read *bool `json:"read,omitempty"`
}

// HasReadState reports whether Read is known. A manually constructed
// Conversation{Read: true} retains its original meaning.
func (c *Conversation) HasReadState() bool {
	return c.readPresent || c.Read
}

func (c *Conversation) UnmarshalJSON(data []byte) error {
	var wire conversationJSON
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*c = Conversation(wire.conversationFields)
	if wire.Read != nil {
		c.Read = *wire.Read
		c.readPresent = true
	}
	return nil
}

func (c Conversation) MarshalJSON() ([]byte, error) {
	wire := conversationJSON{conversationFields: conversationFields(c)}
	if c.HasReadState() {
		wire.Read = &c.Read
	}
	return json.Marshal(wire)
}

type NotificationStatus string

const (
	NotificationStatusActive NotificationStatus = "ACTIVE"
	NotificationStatusMute   NotificationStatus = "MUTE"
)

type ConversationState string

const (
	ConversationStatePending  ConversationState = "PENDING"
	ConversationStateAccepted ConversationState = "ACCEPTED"
)

type DisabledFeature struct {
	DisabledFeature ConversationFeature `json:"disabledFeature,omitempty"`
}

type ConversationFeature string

const (
	ConversationFeatureReply             ConversationFeature = "REPLY"
	ConversationFeatureReactions         ConversationFeature = "REACTIONS"
	ConversationFeatureEditMessage       ConversationFeature = "EDIT_MESSAGE"
	ConversationFeatureDeleteMessage     ConversationFeature = "DELETE_MESSAGE"
	ConversationFeatureReplyToMessage    ConversationFeature = "REPLY_TO_MESSAGE"
	ConversationFeatureSendVoiceMessage  ConversationFeature = "SEND_VOICE_MESSAGE"
	ConversationFeatureAddParticipant    ConversationFeature = "ADD_PARTICIPANT"
	ConversationFeatureRemoveParticipant ConversationFeature = "REMOVE_PARTICIPANT"
	ConversationFeatureRename            ConversationFeature = "RENAMED_CONVERSATION"
)

// MessagingParticipant represents a
// com.linkedin.messenger.MessagingParticipant object.
type MessagingParticipant struct {
	ParticipantType ParticipantType `json:"participantType,omitempty"`
	EntityURN       URN             `json:"entityUrn,omitzero"`
}

type ParticipantType struct {
	Member       *MemberParticipantInfo       `json:"member,omitempty"`
	Organization *OrganizationParticipantInfo `json:"organization,omitempty"`
	Custom       *CustomParticipantInfo       `json:"custom,omitempty"`
	Agent        *AgentParticipantInfo        `json:"agent,omitempty"`
}

// MemberParticipantInfo represents a
// com.linkedin.messenger.MemberParticipantInfo object.
type MemberParticipantInfo struct {
	ProfileURL     string         `json:"profileUrl,omitempty"`
	FirstName      AttributedText `json:"firstName,omitempty"`
	LastName       AttributedText `json:"lastName,omitempty"`
	ProfilePicture *VectorImage   `json:"profilePicture,omitempty"`
	Pronoun        any            `json:"pronoun,omitempty"`
	Headline       AttributedText `json:"headline,omitempty"`
	Distance       MemberDistance `json:"distance,omitempty"`
}

type MemberDistance string

const MemberDistanceFirst MemberDistance = "DISTANCE_1"

// OrganizationParticipantInfo represents a
// com.linkedin.messenger.OrganizationParticipantInfo object.
type OrganizationParticipantInfo struct {
	Name    AttributedText `json:"name,omitempty"`
	Logo    *VectorImage   `json:"logo,omitempty"`
	PageURL string         `json:"pageUrl,omitempty"`
}

// CustomParticipantInfo represents a
// com.linkedin.messenger.CustomParticipantInfo object.
type CustomParticipantInfo struct {
	Name  AttributedText `json:"name,omitempty"`
	Image *VectorImage   `json:"image,omitempty"`
}

// AgentParticipantInfo represents a
// com.linkedin.messenger.AgentParticipantInfo object.
type AgentParticipantInfo struct {
	Name           AttributedText `json:"name,omitempty"`
	ProfilePicture *VectorImage   `json:"profilePicture,omitempty"`
}

func (c *Client) GetConversationsPage(ctx context.Context, nextCursor string) (*CollectionResponse[ConversationCursorMetadata, Conversation], error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	zerolog.Ctx(ctx).Info().
		Bool("has_cursor", nextCursor != "").
		Msg("Getting conversations page")
	var response GraphQlResponse
	_, err := c.newAuthedRequest(http.MethodGet, linkedInVoyagerMessagingGraphQLURL).
		WithGraphQLQuery(graphQLQueryIDMessengerConversationsWithCursor, map[string]string{
			"mailboxUrn": url.QueryEscape(c.userEntityURN.WithPrefix("urn", "li", "fsd_profile").String()),
			"nextCursor": url.QueryEscape(nextCursor),
			"count":      "20",
			"query":      "(predicateUnions:List((conversationCategoryPredicate:(category:PRIMARY_INBOX))))",
		}).
		Do(ctx, &response)
	if err != nil {
		return nil, err
	}
	if response.Data.MessengerConversationsByCategoryQuery == nil {
		return nil, ErrMissingGraphQLData
	}
	return response.Data.MessengerConversationsByCategoryQuery, nil
}

func (c *Client) GetConversationsBySyncToken(ctx context.Context) (*CollectionResponse[ConversationSyncMetadata, Conversation], error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	page, err := c.GetConversationsSince(ctx, c.conversationsSyncToken)
	if err != nil {
		return nil, err
	}
	c.conversationsSyncToken = page.Metadata.NewSyncToken
	c.handlers.onConversationsSyncToken(ctx, page.Metadata.NewSyncToken)
	return page, nil
}

// GetConversationsSince keeps the caller's checkpoint independent of other consumers.
func (c *Client) GetConversationsSince(ctx context.Context, token string) (*CollectionResponse[ConversationSyncMetadata, Conversation], error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	zerolog.Ctx(ctx).Info().Msg("Getting conversations")
	req := c.newAuthedRequest(http.MethodGet, linkedInVoyagerMessagingGraphQLURL)
	mailboxUrn := url.QueryEscape(c.userEntityURN.WithPrefix("urn", "li", "fsd_profile").String())
	if token != "" {
		req.WithGraphQLQuery(graphQLQueryIDMessengerConversationsWithSyncToken, map[string]string{
			"mailboxUrn": mailboxUrn,
			"syncToken":  url.QueryEscape(token),
		})
	} else {
		req.WithGraphQLQuery(graphQLQueryIDMessengerConversations, map[string]string{
			"mailboxUrn": mailboxUrn,
		})
	}
	var response GraphQlResponse
	_, err := req.Do(ctx, &response)
	if err != nil {
		return nil, err
	} else if response.Data.MessengerConversationsBySyncToken == nil {
		return nil, ErrMissingGraphQLData
	}
	return response.Data.MessengerConversationsBySyncToken, nil
}

func (c *Client) GetConversationsByRecipient(ctx context.Context, recipient URN) ([]Conversation, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	var response GraphQlResponse
	_, err := c.newAuthedRequest(http.MethodGet, linkedInVoyagerMessagingGraphQLURL).
		WithGraphQLQuery(graphQLQueryIDMessengerConversationsByRecipients, map[string]string{
			"mailboxUrn": url.QueryEscape(c.userEntityURN.AsFsdProfile().String()),
			"recipients": "List(" + url.QueryEscape(recipient.String()) + ")",
		}).
		Do(ctx, &response)
	if err != nil {
		return nil, err
	} else if response.Data.MessengerConversationsByRecipients == nil {
		return nil, ErrMissingGraphQLData
	}
	return response.Data.MessengerConversationsByRecipients.Elements, nil
}

func (c *Client) DeleteConversation(ctx context.Context, conversationURN URN) error {
	return c.deleteConversation(ctx, conversationURN, false)
}

// DeleteConversationWithThrottleRetry serializes bulk deletes and retries transient HTTP responses.
// Regular provider deletes remain single-attempt even on an ambiguous server error.
func (c *Client) DeleteConversationWithThrottleRetry(ctx context.Context, conversationURN URN) error {
	c.deleteConversationLock.Lock()
	defer c.deleteConversationLock.Unlock()
	return c.deleteConversation(ctx, conversationURN, true)
}

func (c *Client) deleteConversation(ctx context.Context, conversationURN URN, retryThrottled bool) error {
	url := fmt.Sprintf("%s/%s", linkedInMessagingDashMessengerConversationsURL, url.QueryEscape(conversationURN.String()))
	req := c.newAuthedRequest(http.MethodDelete, url).
		WithCSRF().
		WithWebpageHeaders().
		WithXLIHeaders()
	if retryThrottled {
		req = req.WithThrottleRetry()
	}
	_, err := req.Do(ctx, nil)
	return err
}

type DecoratedConversation struct {
	Result Conversation `json:"result,omitempty"`
}

type RenameConversationBody struct {
	Title string `json:"title"`
}

func (c *Client) RenameConversation(ctx context.Context, conversationURN URN, title string) error {
	url := fmt.Sprintf("%s/%s", linkedInMessagingDashMessengerConversationsURL, url.QueryEscape(conversationURN.String()))
	body := GraphQLPatchBody{Patch: Patch{Set: RenameConversationBody{Title: title}}}
	req := c.newAuthedRequest(http.MethodPost, url).
		WithCSRF().
		WithXLIHeaders().
		WithJSONPayload(body)
	_, err := req.Do(ctx, nil)
	return err
}

type conversationCategoryPayload struct {
	ConversationURNs []URN  `json:"conversationUrns"`
	Category         string `json:"category"`
}

func (c *Client) SetConversationStarred(ctx context.Context, conversationURN URN, starred bool) error {
	action := "removeCategory"
	if starred {
		action = "addCategory"
	}
	_, err := c.newAuthedRequest(http.MethodPost, linkedInMessagingDashMessengerConversationsURL).
		WithQueryParam("action", action).
		WithCSRF().
		WithContentType(contentTypePlaintextUTF8).
		WithXLIHeaders().
		WithJSONPayload(conversationCategoryPayload{ConversationURNs: []URN{conversationURN}, Category: "STARRED"}).
		Do(ctx, nil)
	return err
}

type NotificationStatusBody struct {
	NotificationStatus NotificationStatus `json:"notificationStatus"`
}

func (c *Client) SetNotificationStatus(ctx context.Context, conversationURN URN, status NotificationStatus) error {
	url := fmt.Sprintf("%s/%s", linkedInMessagingDashMessengerConversationsURL, url.QueryEscape(conversationURN.String()))
	body := GraphQLPatchBody{Patch: Patch{Set: NotificationStatusBody{NotificationStatus: status}}}
	_, err := c.newAuthedRequest(http.MethodPost, url).
		WithCSRF().
		WithXLIHeaders().
		WithJSONPayload(body).
		Do(ctx, nil)
	return err
}

func (c *Client) manageParticipants(ctx context.Context, conversationURN URN, participants []URN, action string) error {
	payload := ParticipantsPayload{
		ConversationURN: conversationURN,
		Participants:    participants,
	}
	_, err := c.newAuthedRequest(http.MethodPost, linkedInMessagingDashMessengerConversationsURL).
		WithJSONPayload(payload).
		WithQueryParam("action", action).
		WithCSRF().
		WithContentType(contentTypePlaintextUTF8).
		WithXLIHeaders().
		Do(ctx, nil)
	return err
}

type ParticipantsPayload struct {
	ConversationURN URN   `json:"conversationUrn,omitempty"`
	Participants    []URN `json:"participants,omitempty"`
}

func (c *Client) AddParticipants(ctx context.Context, conversationURN URN, participants []URN) error {
	prefix := "urn:li:fsd_profile"
	for i, p := range participants {
		participants[i] = p.WithPrefix(prefix)
	}
	return c.manageParticipants(ctx, conversationURN, participants, "addParticipants")
}

func (c *Client) RemoveParticipants(ctx context.Context, conversationURN URN, participants []URN) error {
	prefix := "urn:li:msg_messagingParticipant:urn:li:fsd_profile"
	for i, p := range participants {
		participants[i] = p.WithPrefix(prefix)
	}
	return c.manageParticipants(ctx, conversationURN, participants, "removeParticipants")
}

package linkedingo

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"
	"testing/synctest"
)

func TestMessageConversationURN(t *testing.T) {
	const room = "urn:li:msg_conversation:(urn:li:fsd_profile:owner,thread==)"
	for _, tc := range []struct{ name, body, want string }{
		{"nested", `{"conversation":{"entityUrn":"` + room + `"}}`, room},
		{"empty", `{"conversationUrn":":","conversation":{"entityUrn":"` + room + `"}}`, room},
		{"explicit", `{"conversationUrn":"` + room + `","conversation":{"entityUrn":"urn:li:msg_conversation:other"}}`, room},
		{"null", `{"conversationUrn":null}`, ""},
		{"absent", `{"conversation":{}}`, ""},
		{"backend only", `{"backendConversationUrn":"urn:li:messagingThread:other"}`, ""},
		{"wrong nested type", `{"conversation":{"entityUrn":"urn:li:fsd_profile:owner"}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var decoded Message
			if err := json.Unmarshal([]byte(tc.body), &decoded); err != nil {
				t.Fatal(err)
			}
			if decoded.ConversationURN != NewURN(tc.want) {
				t.Fatalf("unexpected resolved conversation %v", decoded.ConversationURN)
			}
			data, err := json.Marshal(decoded)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(data, []byte(`"entityUrn":":"`)) {
				t.Fatal("empty message, conversation or sender ID must not appear as a colon")
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(data, &fields); err != nil {
				t.Fatal(err)
			}
			v, present := fields["conversationUrn"]
			if present != (tc.want != "") || present && string(v) != `"`+tc.want+`"` {
				t.Fatalf("conversationUrn %s", v)
			}
			if _, present := fields["backendConversationUrn"]; present && tc.name != "backend only" {
				t.Fatal("unexpected backend identifier")
			}
		})
	}
}

func TestNewChatFirstMessage(t *testing.T) {
	recipient := NewURN("urn:li:fsd_profile:recipient")
	participants := []URN{recipient}
	image := SendFile{AssetURN: NewURN("urn:li:digitalmediaAsset:photo")}
	body := SendMessageBody{Text: "first message"}
	for _, tc := range []struct {
		name, text, token string
		image             bool
	}{
		{"legacy", "New chat", "", false},
		{"text", body.Text, "", false},
		{"image", body.Text, "", true},
		{"transaction", body.Text, "caller-token", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var payload sendMessagePayload
			calls := 0
			client := postTestClient(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != http.MethodPost || r.URL.Query().Get("action") != "createMessage" {
					t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				return voyagerReply(`{"value":{"entityUrn":"urn:li:msg_message:m","conversationUrn":"urn:li:msg_conversation:c"}}`), nil
			})
			var err error
			switch tc.name {
			case "legacy":
				_, err = client.NewChat(t.Context(), "", participants)
			case "text":
				_, err = client.NewChatWithMessage(t.Context(), "", participants, body)
			case "image":
				_, err = client.NewChatWithImage(t.Context(), recipient, body, image)
			case "transaction":
				_, err = client.NewChatWithTransaction(t.Context(), "", participants, body, []SendRenderContent{{File: &image}}, tc.token)
			}
			msg := payload.Message
			if err != nil || calls != 1 || len(payload.HostRecipientURNs) != 1 || payload.HostRecipientURNs[0] != recipient {
				t.Fatalf("create: calls=%d recipients=%v err=%v", calls, payload.HostRecipientURNs, err)
			}
			if msg.Body.Text != tc.text || msg.OriginToken == "" || tc.token != "" && msg.OriginToken != tc.token {
				t.Fatalf("unexpected first message: %+v", msg)
			}
			render := msg.RenderContentUnions
			if tc.image {
				if len(render) != 1 || render[0].File == nil || render[0].File.AssetURN != image.AssetURN {
					t.Fatal("missing image on first message")
				}
			} else if len(render) != 0 {
				t.Fatal("text message has an attachment")
			}
		})
	}
}

func TestDeleteConversationRetryPolicy(t *testing.T) {
	for _, tc := range []struct {
		name          string
		bulk          bool
		status, calls int
		unknown       bool
	}{
		{"single", false, http.StatusInternalServerError, 1, true},
		{"bulk throttle", true, http.StatusTooManyRequests, 2, false},
		{"bulk server error", true, http.StatusInternalServerError, 2, false},
		{"bulk lost response", true, 0, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				client := postTestClient(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.Method != http.MethodDelete {
						t.Fatalf("expected delete, got %s", r.Method)
					}
					resp := voyagerReply("")
					if calls == 1 {
						if tc.status == 0 {
							return nil, io.ErrUnexpectedEOF
						}
						resp.StatusCode = tc.status
					}
					return resp, nil
				})
				remove := client.DeleteConversation
				if tc.bulk {
					remove = client.DeleteConversationWithThrottleRetry
				}
				err := remove(t.Context(), NewURN("urn:li:msg_conversation:room"))
				if calls != tc.calls || (err != nil) != tc.unknown || errors.Is(err, ErrWriteOutcomeUnknown) != tc.unknown {
					t.Fatalf("calls=%d err=%v", calls, err)
				}
			})
		})
	}
}

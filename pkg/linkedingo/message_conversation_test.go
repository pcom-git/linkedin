package linkedingo

import (
	"bytes"
	"encoding/json"
	"testing"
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

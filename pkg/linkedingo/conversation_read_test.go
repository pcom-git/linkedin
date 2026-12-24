package linkedingo

import (
	"encoding/json"
	"testing"
)

func TestConversationReadState(t *testing.T) {
	// Reuse the destination to ensure the previous read state cannot leak.
	var conv Conversation
	for _, tc := range []struct {
		name, input, want string
	}{
		{"read", `{"read":true}`, "true"},
		{"unread", `{"read":false,"unreadCount":0}`, "false"},
		{"absent", `{"unreadCount":0}`, ""},
		{"restored", `{"read":true}`, "true"},
		{"null", `{"read":null}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := json.Unmarshal([]byte(tc.input), &conv); err != nil {
				t.Fatal(err)
			}
			if conv.HasReadState() != (tc.want != "") || conv.Read != (tc.want == "true") {
				t.Fatalf("read=%t, known=%t", conv.Read, conv.HasReadState())
			}
			checkReadJSON(t, conv, tc.want)
		})
	}
	if err := json.Unmarshal([]byte(`{"read":"false"}`), &conv); err == nil {
		t.Fatal("accepted a string as a boolean")
	}
	checkReadJSON(t, Conversation{Read: true}, "true")
	checkReadJSON(t, Conversation{}, "")
}

func checkReadJSON(t *testing.T, conv Conversation, want string) {
	t.Helper()
	raw, err := json.Marshal(conv)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if got := string(fields["read"]); got != want {
		t.Fatalf("serialized read=%q, want %q", got, want)
	}
}

func TestConversationNestedReadState(t *testing.T) {
	const raw = `{"entityUrn":"urn:li:msg_conversation:outer","read":false,"messages":{"elements":[{"entityUrn":"urn:li:msg_message:m","conversation":{"entityUrn":"urn:li:msg_conversation:inner","read":true}}]}}`
	var c Conversation
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	checkReadJSON(t, c, "false")
	if c.EntityURN.String() != "urn:li:msg_conversation:outer" || len(c.Messages.Elements) != 1 {
		t.Fatal("missing conversation or message")
	}
	msg := c.Messages.Elements[0]
	if msg.ConversationURN.String() != "urn:li:msg_conversation:inner" {
		t.Fatal("missing nested conversation ID")
	}
	checkReadJSON(t, msg.Conversation, "true")
}

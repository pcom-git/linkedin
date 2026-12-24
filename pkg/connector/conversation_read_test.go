package connector

import (
	"encoding/json"
	"testing"

	"go.mau.fi/util/jsontime"

	"go.mau.fi/mautrix-linkedin/pkg/linkedingo"
)

func TestConversationReadChangesIgnoreMissingState(t *testing.T) {
	client := LinkedInClient{
		conversationLastRead:  map[linkedingo.URN]jsontime.UnixMilli{},
		conversationReadState: map[linkedingo.URN]ConversationReadState{},
	}
	for _, tc := range []struct {
		input   string
		changed bool
	}{
		{`{}`, false},
		{`{"read":true}`, false},
		{`{}`, false},
		{`{"read":false}`, true},
		{`{"read":null}`, false},
		{`{"read":false}`, false},
		{`{"read":true}`, true},
	} {
		var conv linkedingo.Conversation
		if err := json.Unmarshal([]byte(tc.input), &conv); err != nil {
			t.Fatal(err)
		}
		conv.EntityURN = linkedingo.NewURN("urn:li:msg_conversation:thread")
		if got := client.updateConversationReadState(&conv); got != tc.changed {
			t.Errorf("%s: changed=%v, want %v", tc.input, got, tc.changed)
		}
	}
}

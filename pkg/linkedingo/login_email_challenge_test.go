package linkedingo

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEmailChallengeRequiresMatchingNavigation(t *testing.T) {
	const nav = `{"$type":"proto.sdui.actions.core.Navigate","value":{"content":{"screen":{"screenId":"com.linkedin.sdui.flagshipnav.trustinterventions.EmailPinChallengeScreen","url":"","requestedArguments":{"payload":{"flowData":{"challengeId":"unit-test-id"}}}}}}}`
	completion := map[string]any{"requestedArguments": map[string]any{"payload": map[string]any{"challengeId": "unit-test-id"}}}
	for _, tc := range []struct {
		name, actions string
		accept        bool
	}{
		{"email", nav, true},
		{"versioned email", strings.Replace(nav, "EmailPinChallengeScreen", "EmailPinChallengeV2", 1), true},
		{"numeric suffix", strings.Replace(nav, "EmailPinChallengeScreen", "EmailPinChallengeScreen.1", 1), true},
		{"versioned generic", strings.Replace(nav, "EmailPinChallengeScreen", "IdentityCheckChallengeScreen.2", 1), true},
		{"interactive verification", strings.Replace(nav, "EmailPinChallengeScreen", "CaptchaChallengeScreen.2", 1), false},
		{"wrong namespace", strings.Replace(nav, "trustinterventions", "other", 1), false},
		{"duplicate", nav + "," + nav, false},
		{"mismatch", strings.Replace(nav, "unit-test-id", "different", 1), false},
		{"empty id", strings.Replace(nav, "unit-test-id", "", 1), false},
		{"foreign link", strings.Replace(nav, `"url":""`, `"url":"https://untrusted.invalid/"`, 1), false},
		{"unexpected action", strings.Replace(nav, "Navigate", "Other", 1), false},
		{"unexpected screen", strings.Replace(nav, "EmailPinChallenge", "EmailProfile", 1), false},
		{"URL parameters", strings.Replace(nav, "EmailPinChallenge", "EmailPinChallenge?x=", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte(`0:{"response":{"completionAction":{"actions":[` + tc.actions + `]}}}`)
			screen, issue := emailChallengeScreen(data, completion)
			if (screen != nil) != tc.accept || (issue == "") != tc.accept {
				t.Fatal("wrong screen decision")
			}
		})
	}
}
func TestEmailChallengeBinding(t *testing.T) {
	const verify = `{"requestId":"com.linkedin.sdui.requests.challenges.verifyChallengeRequest","requestedArguments":{"requestedStateKeys":[{"key":{"value":{"$case":"id","id":"mailCode"}}}],"payload":{"flowData":{"challengeId":"unit-test-id"}}}}`
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"normal", verify, true},
		{"wrong challenge", strings.Replace(verify, "unit-test-id", "unrelated", 1), false},
		{"different code", strings.Replace(verify, "mailCode", "postalCode", 1), false},
		{"different request", strings.Replace(verify, "verifyChallengeRequest", "other", 1), false},
		{"foreign state", strings.Replace(verify, "mailCode", "password", 1), false},
		{"encrypted", strings.Replace(verify, `"key":`, `"isEncrypted":true,"key":`, 1), false},
		{"wrong namespace", strings.Replace(verify, `"key":`, `"namespace":"Other","key":`, 1), false},
		{"unrecognized type", strings.Replace(verify, `"$case":"id"`, `"$case":"other"`, 1), false},
		{"missing key", strings.Replace(verify, "requestedStateKeys", "other", 1), false},
		{"remember only", strings.Replace(verify, "mailCode", "rememberDevice", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var action map[string]any
			if err := json.Unmarshal([]byte(tc.body), &action); err != nil {
				t.Fatal(err)
			}
			e := emailChallenge{completion: map[string]any{"requestedArguments": map[string]any{"payload": map[string]any{"challengeId": "unit-test-id"}}}}
			if e.bind(action) != tc.ok {
				t.Fatal("wrong binding decision")
			}
		})
	}
}

func TestChallengeCompletionBoundToRoute(t *testing.T) {
	completion := func(id, value string) map[string]any {
		return map[string]any{
			"requestId": passwordAuthenticationRequest,
			"requestedArguments": map[string]any{
				"requestedStateKeys": []any{},
				"payload":            map[string]any{"authenticationType": "AuthenticationType_UNKNOWN", "challengeId": id, "chpToken": value},
			},
		}
	}
	primary := completion("test-one", "a")
	alternate := completion("test-two", "b")
	for _, rows := range [][]any{
		{primary, alternate}, {alternate, primary}, {primary, primary}, {map[string]any{"nested": []any{alternate, primary}}},
	} {
		got := findChallengeCompletion(rows, "test-one")
		if object(object(got["requestedArguments"])["payload"])["chpToken"] != "a" {
			t.Fatal("did not select action for the requested challenge")
		}
	}
	if findChallengeCompletion([]any{primary, alternate}, "different") != nil ||
		findChallengeCompletion([]any{primary, alternate}, "") != nil ||
		findChallengeCompletion([]any{primary, completion("test-one", "other")}, "test-one") != nil {
		t.Fatal("ambiguous or mismatched completion")
	}
}

func TestEmailFormActionSelection(t *testing.T) {
	const row = `0:{"requestId":"com.linkedin.sdui.requests.challenges.verifyChallengeRequest","requestedArguments":{"requestedStateKeys":[{"key":{"value":{"$case":"id","id":"emailPinChallengePinStateBinding"}}}],"payload":{"flowData":{"challengeId":"synthetic-only"}}}}`
	completion := map[string]any{"requestedArguments": map[string]any{"payload": map[string]any{"challengeId": "synthetic-only"}}}
	other := strings.Replace(row, "synthetic-only", "other-private", 1)
	alternate := strings.Replace(row, "emailPinChallengePinStateBinding", "mailCode", 1)
	for _, tc := range []struct{ name, input, issue string }{
		{"repeated", row + "\n" + row, ""},
		{"other challenge first", other + "\n" + row, ""},
		{"other challenge last", row + "\n" + other, ""},
		{"rejected identifiers", other, "unsupported_binding"},
		{"ambiguous", row + "\n" + alternate, "ambiguous_form"},
		{"missing", `0:{"response":{}}`, "missing_verify_action"},
		{"unsupported field", strings.Replace(row, "emailPinChallengePinStateBinding", "private-password", 1), "unsupported_binding"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			form, diag := parseEmailForm([]byte(tc.input), "test", completion)
			if tc.issue == "" {
				if form == nil || diag != nil || form.pinKey != "emailPinChallengePinStateBinding" {
					t.Fatal("unexpected email form")
				}
				return
			}
			if form != nil || diag == nil || diag.ChallengeIssue != tc.issue {
				t.Fatalf("unexpected failure %v", diag)
			}
			d, err := json.Marshal(diag)
			if err != nil || strings.Contains(string(d), "private") || strings.Contains(string(d), "synthetic-only") || strings.Contains(string(d), "emailPinChallengePinStateBinding") {
				t.Fatal("unsafe diagnostic")
			}
		})
	}
}

func TestEmailChannelNeedsEvidence(t *testing.T) {
	const data = `0:{"requestId":"com.linkedin.sdui.requests.challenges.verifyChallengeRequest","requestedArguments":{"requestedStateKeys":[{"key":{"value":{"$case":"id","id":"pin"}}}],"payload":{"challengeId":"test-only"}}}`
	const prefix = "com.linkedin.sdui.flagshipnav.trustinterventions."
	completion := map[string]any{"requestedArguments": map[string]any{"payload": map[string]any{"challengeId": "test-only"}}}
	for _, tc := range []struct {
		name, screen, key string
		accept            bool
	}{
		{"numeric screen and state", "EmailPinChallengeScreen2", "emailPin2InputBinding", true},
		{"email explicit", "EmailPinChallengeScreen.1", "pin", true},
		{"email binding", "IdentityCheckChallengeScreen.2", "emailPinChallengePinStateBinding", true},
		{"ambiguous pin", "IdentityCheckChallengeScreen.2", "pin", false},
		{"wrong channel", "IdentityCheckChallengeScreen.2", "smsPin", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := strings.Replace(data, `"pin"`, `"`+tc.key+`"`, 1)
			form, info := parseEmailForm([]byte(input), prefix+tc.screen, completion)
			if (form != nil) != tc.accept || (info == nil) != tc.accept {
				t.Fatal("incorrect channel decision")
			}
		})
	}
}

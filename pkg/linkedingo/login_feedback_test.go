package linkedingo

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoginFeedbackPresentation(t *testing.T) {
	const marker = `"viewTrackingSpecs":{"viewName":"identifier-password-inline-feedback"}`
	const text = `"textProps":{"children":["Wrong email or password."]}`
	for _, tc := range []struct{ name, component, want string }{
		{"feedback text", `{` + marker + `,` + text + `}`, "credential_error"},
		{"flight child", `["$","div",null,{` + marker + `,"children":{"props":{` + text + `}}}]`, "credential_error"},
		{"text outside feedback", `{` + text + `}`, ""},
		{"tracking label", `{` + marker + `,"metadata":{"label":"Wrong email or password."}}`, ""},
		{"hidden", `{` + marker + `,"hidden":true,` + text + `}`, ""},
		{"text key", `{` + marker + `,"textProps":{"children":["$","span","Wrong email or password.",{}]}}`, ""},
		{"direct text", `{` + marker + `,"children":"Wrong email or password."}`, "credential_error"},
		{"template", `{` + marker + `,"metadata":{` + text + `}}`, ""},
		{"sibling", `[{` + marker + `},{` + text + `}]`, ""},
		{"flight key", `{` + marker + `,"children":["$","div","Wrong email or password.",{}]}`, ""},
		{"reference", `{` + marker + `,"textProps":{"children":["$1"," "]}}`, ""},
		{"generic with unused label", `{` + marker + `,"label":"Wrong email or password.","textProps":{"children":["Other error"]}}`, "login_feedback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`0:{"response":{"completionAction":{"actions":[{"$type":"proto.sdui.actions.core.ReplaceComponent","value":{"content":{"newComponent":%s}}}]}}}`, tc.component)
			response, err := parsePasswordLoginResponse([]byte(body))
			require.NoError(t, err)
			require.Equal(t, tc.want, response.RejectionPage)
		})
	}
}

func TestLoginFeedbackWithEmailRoute(t *testing.T) {
	const start = `0:{"response":{"completionAction":{"actions":[` +
		`{"$type":"proto.sdui.actions.core.ReplaceComponent","value":{"content":{"newComponent":{"viewTrackingSpecs":{"viewName":"identifier-password-inline-feedback"},%s}}}},` +
		`{"$type":"proto.sdui.actions.core.ServerRequest","value":{"requestId":"com.linkedin.sdui.requests.challenges.routeToChallengeRequest","requestedArguments":{"payload":{"flowData":{"challengeId":"test-id"}}}}},` +
		`{"value":{"requestId":"com.linkedin.sdui.requests.login.authenticate","requestedArguments":{"requestedStateKeys":[],"payload":{"authenticationType":"AuthenticationType_UNKNOWN","challengeId":"test-id","chpToken":"test-value"}}}}]}}}`
	const screen = `0:{"response":{"completionAction":{"actions":[{"$type":"proto.sdui.actions.core.Navigate","value":{"content":{"screen":{"screenId":"com.linkedin.sdui.flagshipnav.trustinterventions.EmailPinChallengeV2","url":"","requestedArguments":{"payload":{"flowData":{"challengeId":"test-id"}}}}}}}]}}}`
	const form = `1:{"requestId":"com.linkedin.sdui.requests.challenges.verifyChallengeRequest","requestedArguments":{"requestedStateKeys":[{"key":{"value":{"$case":"id","id":"emailPinInput"}}}],"payload":{"challengeId":"test-id"}}}`
	for _, tc := range []struct {
		name, field string
		email       bool
	}{
		{"unrelated metadata", `"metadata":{"label":"Wrong email or password."}`, true},
		{"conflicting feedback", `"textProps":{"children":["Wrong email or password."]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts []string
			client := NewPasswordLoginClient(&http.Client{Transport: loginRoundTripper(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet {
					return loginBootstrapResponse(t, req), nil
				}
				posts = append(posts, req.URL.Query().Get("sduiid"))
				require.LessOrEqual(t, len(posts), 3)
				body := []string{fmt.Sprintf(start, tc.field), screen, form}[len(posts)-1]
				return loginHTTPResponse(req, 200, body, nil), nil
			})})
			session, err := client.Login(context.Background(), "alex@example.invalid", "test-only")
			var failure *PasswordLoginError
			require.Nil(t, session)
			require.ErrorAs(t, err, &failure)
			if tc.email {
				require.Equal(t, PasswordLoginChallenge, failure.Kind)
				require.NotNil(t, failure.Checkpoint())
				require.Equal(t, "email", string(failure.Checkpoint().Kind()))
				require.Equal(t, []string{passwordAuthenticationRequest, passwordChallengeRouteRequest, "com.linkedin.sdui.flagshipnav.trustinterventions.EmailPinChallengeV2"}, posts)
			} else {
				require.Equal(t, PasswordLoginRejected, failure.Kind)
				require.Nil(t, failure.Checkpoint())
				require.NotNil(t, failure.Diagnostic)
				require.Equal(t, "authentication_conflict", failure.Diagnostic.PageKind)
				require.True(t, failure.Diagnostic.HasChallengeRoute)
				require.True(t, failure.Diagnostic.HasCompletion)
				require.Equal(t, []string{passwordAuthenticationRequest}, posts)
			}
		})
	}
}

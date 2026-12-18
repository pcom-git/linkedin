package linkedingo

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSDUIAppChallenge(t *testing.T) {
	for _, tc := range []struct{ result, stage string }{
		{"approved", ""}, {"refused", "app_approval_rejected"}, {"expired", "app_approval_expired"},
		{"unresolved", "app_verify"}, {"unrelated", "challenge_screen"}, {"no-completion", "challenge_screen"},
		{"unknown-screen", "challenge_screen"}, {"invalid-poll", "challenge_screen"}, {"unknown-state", "app_poll"},
	} {
		t.Run(tc.result, func(t *testing.T) {
			const start = `0:{"response":{"completionAction":{"actions":[{"$type":"proto.sdui.actions.core.ServerRequest","value":{"requestId":"com.linkedin.sdui.requests.challenges.routeToChallengeRequest","requestedArguments":{"payload":{"flowData":{"challengeId":"test-challenge"}}}}},{"value":{"requestId":"com.linkedin.sdui.requests.login.authenticate","requestedArguments":{"requestedStateKeys":[],"payload":{"authenticationType":"AuthenticationType_UNKNOWN","challengeId":"test-challenge","chpToken":"test-value"}}}}]}}}`
			const screen = `0:{"response":{"completionAction":{"actions":[{"$type":"proto.sdui.actions.core.Navigate","value":{"content":{"screen":{"screenId":"com.linkedin.sdui.flagshipnav.trustinterventions.AppChallengeTriggerScreen","url":"","requestedArguments":{"payload":{"flowData":{"challengeId":"test-challenge"},"pollingConfig":{"totalPollingTimeInSeconds":60,"pollingFrequencyInSeconds":2}}}}}}}]}}}`
			const opened = `1:{"requestId":"com.linkedin.sdui.requests.challenges.fetchChallengeStatus","requestedArguments":{}}`
			const solved = `0:{"response":{"action":{"requestId":"com.linkedin.sdui.requests.challenges.verifyChallengeRequest","requestedArguments":{"payload":{"linkedInAppChallengeArgs":{"isRejectedFromExistingDevice":false}}}}}}`
			attempts := 0
			client := NewPasswordLoginClient(&http.Client{Transport: loginRoundTripper(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet {
					return loginBootstrapResponse(t, req), nil
				}
				attempts++
				h := http.Header{"Date": {time.Unix(1700000000, 0).UTC().Format(http.TimeFormat)}}
				id := req.URL.Query().Get("sduiid")
				var body string
				switch attempts {
				case 1:
					require.Equal(t, passwordAuthenticationRequest, id)
					body = start
					if tc.result == "no-completion" {
						body = strings.ReplaceAll(start, "chpToken", "unrecognized")
					}
				case 2:
					require.Equal(t, passwordChallengeRouteRequest, id)
					body = screen
					switch tc.result {
					case "unrelated":
						body = strings.ReplaceAll(screen, "test-challenge", "different")
					case "unknown-screen":
						body = strings.ReplaceAll(screen, "AppChallengeTriggerScreen", "EmailUnknownScreen")
					case "invalid-poll":
						body = strings.ReplaceAll(screen, `Seconds":2`, `Seconds":0`)
					}
				case 3:
					require.Equal(t, appChallengeScreen, id)
					require.Equal(t, "/flagship-web/rsc-action/actions/navigation", req.URL.Path)
					body = opened
					if tc.result == "unknown-state" {
						body = strings.ReplaceAll(opened, `"requestedArguments":{}`, `"requestedArguments":{"requestedStateKeys":[{"unexpected":true}]}`)
					}
				case 4:
					require.Equal(t, appChallengeStatusRequest, id)
					body = solved
					switch tc.result {
					case "refused":
						body = strings.ReplaceAll(solved, "false", "true")
					case "expired":
						body = `0:{"response":{}}`
						h.Set("Date", time.Unix(1700000090, 0).UTC().Format(http.TimeFormat))
					}
				case 5:
					require.Equal(t, challengeVerifyRequest, id)
					body = `0:{"response":{"stringValue":"Resolved"}}`
					if tc.result == "unresolved" {
						body = `0:{"response":{"stringValue":"Pending"}}`
					}
				case 6:
					require.Equal(t, passwordAuthenticationRequest, id)
					body = loginResponseFixture(t, "/feed/")
					h.Set("Set-Cookie", "li_at=synthetic-session; Path=/; Secure")
				default:
					t.Fatalf("unexpected request %d", attempts)
				}
				return loginHTTPResponse(req, 200, body, h), nil
			})})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			session, err := client.Login(ctx, "synthetic@example.invalid", "synthetic-password")
			require.Nil(t, session)
			var loginErr *PasswordLoginError
			require.ErrorAs(t, err, &loginErr)
			cp := loginErr.Checkpoint()
			if tc.stage == "challenge_screen" {
				require.Nil(t, cp)
				require.Equal(t, PasswordLoginUnsupportedChallenge, loginErr.Kind)
				require.Equal(t, tc.stage, loginErr.Stage)
				b, e := json.Marshal(loginErr.Diagnostic)
				require.NoError(t, e)
				require.NotContains(t, string(b), "test-challenge")
				require.NotContains(t, string(b), "test-value")
				require.NotContains(t, string(b), "EmailUnknownScreen")
				require.Equal(t, 2, attempts)
				return
			}
			require.NotNil(t, cp)
			require.Equal(t, PasswordCheckpointApp, cp.Kind())
			require.False(t, cp.CanTryAnotherWay())
			_, e := cp.SubmitCode(ctx, "123456")
			require.Error(t, e)
			require.Equal(t, 2, attempts)
			session, err = cp.WaitForApp(ctx)
			if tc.stage != "" {
				require.Nil(t, session)
				require.ErrorAs(t, err, &loginErr)
				require.Equal(t, tc.stage, loginErr.Stage)
				require.Less(t, attempts, 6)
			} else {
				require.NoError(t, err)
				require.NotNil(t, session)
				require.Equal(t, 6, attempts)
			}
		})
	}
}

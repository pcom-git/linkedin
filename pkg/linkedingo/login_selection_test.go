package linkedingo

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPasswordFormSelection(t *testing.T) {
	fixture, err := parsePasswordLoginPage([]byte(passwordBootstrapFixture(t)))
	require.NoError(t, err)

	variant := func(label, field string) map[string]any {
		action := maps.Clone(fixture.Action)
		args := maps.Clone(fixture.Arguments)
		payload := maps.Clone(fixture.Payload)
		payload["password"] = map[string]any{"key": field, "namespace": "MemoryNamespace"}
		args["payload"] = payload
		action["requestedArguments"] = args
		action["testLabel"] = label
		return action
	}
	bootstrap := func(row any) []byte {
		chunks := []string{"1:" + string(mustJSON(t, row)) + "\n"}
		return []byte(fmt.Sprintf(`<script id="rehydrate-data">window.__como_rehydration__ = %s;</script>`, mustJSON(t, chunks)))
	}
	a := variant("a", "password-state")
	b := variant("b", "password-state")
	conflict := variant("c", "different-state")

	t.Run("equivalent actions are stable", func(t *testing.T) {
		data := bootstrap(map[string]any{"first": a, "second": b})
		for range 100 {
			page, err := parsePasswordLoginPage(data)
			require.NoError(t, err)
			require.Equal(t, "a", page.Action["testLabel"])
		}
	})
	t.Run("ordered actions preserve priority", func(t *testing.T) {
		page, err := parsePasswordLoginPage(bootstrap([]any{b, a}))
		require.NoError(t, err)
		require.Equal(t, "b", page.Action["testLabel"])
	})
	t.Run("conflicting sibling bindings never submit", func(t *testing.T) {
		data := bootstrap(map[string]any{"first": a, "second": conflict})
		posts := 0
		client := NewPasswordLoginClient(&http.Client{Transport: loginRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet {
				posts++
				return loginHTTPResponse(req, 400, "", nil), nil
			}
			resp := loginBootstrapResponse(t, req)
			return loginHTTPResponse(req, 200, string(data), resp.Header), nil
		})})
		session, err := client.Login(context.Background(), "alex@example.invalid", "test-only")
		require.Nil(t, session)
		require.Zero(t, posts)
		var failure *PasswordLoginError
		require.ErrorAs(t, err, &failure)
		require.Equal(t, PasswordLoginUnsupported, failure.Kind)
		require.NotNil(t, failure.Diagnostic)
		require.Equal(t, "ambiguous_password_form", failure.Diagnostic.PageKind)
	})
}

func TestLoginBootstrapRedirectKeepsOnlyLoginPath(t *testing.T) {
	for _, path := range []string{"/login/", "/flagship-web/login", "/flagship-web/login/"} {
		t.Run(path, func(t *testing.T) {
			posts := 0
			client := NewPasswordLoginClient(&http.Client{Transport: loginRoundTripper(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet {
					if req.URL.Path == "/login" {
						return loginHTTPResponse(req, 302, "", http.Header{"Location": {path + "?trk=private-sentinel"}}), nil
					}
					require.Equal(t, path, req.URL.Path)
					return loginBootstrapResponse(t, req), nil
				}
				posts++
				require.Equal(t, "https://www.linkedin.com"+path, req.Header.Get("Referer"))
				return loginHTTPResponse(req, 200, `0:{"response":{"errors":[{}]}}`, nil), nil
			})})
			_, err := client.Login(t.Context(), "alex@example.invalid", "synthetic-password")
			require.True(t, IsPasswordLoginError(err, PasswordLoginRejected))
			require.Equal(t, 1, posts)
			require.Equal(t, "login", loginResponseRoute(path+"?trk=private-sentinel"))
		})
	}
}

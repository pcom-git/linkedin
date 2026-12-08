package linkedingo

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestLoginUserAgentAppliesWithoutConflictingClientHints(t *testing.T) {
	c := NewPasswordLoginClient(&http.Client{})
	if err := c.SetUserAgent("Mozilla/5.0 custom-browser"); err != nil {
		t.Fatal(err)
	}
	if c.headers.Get("User-Agent") != "Mozilla/5.0 custom-browser" {
		t.Fatal("UA not applied")
	}
	for _, key := range []string{"Sec-Ch-Ua", "Sec-Ch-Ua-Platform", "Sec-Ch-Ua-Mobile"} {
		if c.headers.Get(key) != "" {
			t.Fatalf("conflicting hint %s", key)
		}
	}
	client := NewClient(context.Background(), NewURN(""), NewEmptyStringCookieJar(), "", "", "", Handlers{})
	client.SetBrowserHeaders(c.headers)
	if client.browserHeaders.Get("User-Agent") != c.headers.Get("User-Agent") {
		t.Fatal("UA not reused")
	}
}

func TestUserAgentStaysConsistentAcrossLoginAndVerification(t *testing.T) {
	const ua = "Mozilla/5.0 test-custom-browser"
	client := NewPasswordLoginClient(&http.Client{Transport: loginRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("User-Agent") != ua || r.Header.Get("Sec-Ch-Ua") != "" {
			t.Fatalf("inconsistent browser headers on %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/login":
			return loginBootstrapResponse(t, r), nil
		case "/flagship-web/rsc-action/actions/server-request":
			return loginHTTPResponse(r, 200, loginResponseFixture(t, "/checkpoint/challenge/test"), nil), nil
		case "/checkpoint/challenge/test":
			return loginHTTPResponse(r, 200, emailCheckpointFixture("csrf"), nil), nil
		case "/checkpoint/challenge/verify":
			return loginHTTPResponse(r, 303, "", http.Header{"Location": {"/feed/"}, "Set-Cookie": {"li_at=test; Path=/; Secure"}}), nil
		case "/feed/":
			return loginHTTPResponse(r, 200, "ok", nil), nil
		default:
			t.Fatal("unexpected request")
			return nil, io.EOF
		}
	})})
	if err := client.SetUserAgent(ua); err != nil {
		t.Fatal(err)
	}
	_, err := client.Login(context.Background(), "user@example.invalid", "password")
	loginErr, ok := err.(*PasswordLoginError)
	if !ok || loginErr.Checkpoint() == nil {
		t.Fatalf("missing checkpoint: %v", err)
	}
	session, err := loginErr.Checkpoint().SubmitCode(context.Background(), "123456")
	if err != nil || session == nil || session.BrowserHeaders.Get("User-Agent") != ua {
		t.Fatalf("session UA missing: %v", err)
	}
	if strings.Contains(session.BrowserHeaders.Get("Sec-Ch-Ua"), "141") {
		t.Fatal("default hint leaked")
	}
}
func TestUserAgentRejectsInvalidHeader(t *testing.T) {
	c := NewPasswordLoginClient(nil)
	if err := c.SetUserAgent("test\r\nInjected: secret"); err == nil {
		t.Fatal("expected invalid UA error")
	}
	if c.headers.Get("User-Agent") != UserAgent {
		t.Fatal("invalid UA changed defaults")
	}
}

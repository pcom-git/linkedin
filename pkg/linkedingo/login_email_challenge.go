package linkedingo

import (
	"context"
	"net/http"
	"reflect"
	"regexp"
	"strings"
)

// Only use a LinkedIn-provided email verification action. Neither an email
// screen name nor a challenge ID alone is enough to accept a code.
type emailChallenge struct {
	screenID            string
	verify, completion  map[string]any
	pinKey, rememberKey string
}

// Screen names are supplied by the server, never by the caller. Versioned
// trust interventions sometimes identify the channel only in the form.
// Navigation is limited to a single local SDUI screen, with no URL.
var challengeScreenID = regexp.MustCompile(`^com\.linkedin\.sdui\.flagshipnav\.trustinterventions\.[a-zA-Z][a-zA-Z0-9_]*(?:[.-][a-zA-Z0-9_]+)*$`)

func codeScreenKind(name string) string {
	if len(name) > 200 || !challengeScreenID.MatchString(name) {
		return ""
	}
	kind := strings.ToLower(strings.TrimPrefix(name, "com.linkedin.sdui.flagshipnav.trustinterventions."))
	for _, marker := range []string{"captcha", "arkose", "humanverification", "puzzle"} {
		if strings.Contains(kind, marker) {
			return "interactive_challenge_screen"
		}
	}
	if strings.Contains(kind, "email") && (strings.Contains(kind, "challenge") || strings.Contains(kind, "pin") || strings.Contains(kind, "verification") || strings.Contains(kind, "otp")) {
		return "email_challenge_screen"
	}
	if strings.Contains(kind, "challengescreen") && !strings.HasSuffix(kind, "challengescreen") &&
		!strings.Contains(kind, "sms") && !strings.Contains(kind, "phone") && !strings.Contains(kind, "appchallenge") {
		return "versioned_challenge_screen"
	}
	return ""
}

var emailCodeState = regexp.MustCompile(`(?i)^(?:email|mail|login|verification|verify|security|challenge|input|oneTime|pass|field|_)*(?:pin|code|otp)(?:pin|code|otp|verification|input|field|value|state|binding|challenge|text|_|[0-9])*$`)

func emailChallengeScreen(data []byte, completion map[string]any) (map[string]any, string) {
	reason := "missing_challenge"
	var screen map[string]any
	count := 0
	proof := object(object(completion["requestedArguments"])["payload"])
	visitFlightRows(data, func(id string, row any) {
		if id != "0" {
			return
		}
		actions, _ := object(object(object(row)["response"])["completionAction"])["actions"].([]any)
		for _, item := range actions {
			act := object(item)
			if act["$type"] != "proto.sdui.actions.core.Navigate" {
				continue
			}
			candidate := object(object(object(act["value"])["content"])["screen"])
			flow := object(object(object(candidate["requestedArguments"])["payload"])["flowData"])
			if !validLoginProof(flow, "challengeId") {
				continue
			}
			count++
			name, _ := candidate["screenId"].(string)
			kind := codeScreenKind(name)
			switch {
			case candidate["url"] != "":
				reason = "unexpected_destination"
			case kind != "email_challenge_screen" && kind != "versioned_challenge_screen":
				reason = "unsupported_screen"
			case flow["challengeId"] != proof["challengeId"]:
				reason = "challenge_mismatch"
			default:
				screen = candidate
				reason = ""
			}
		}
	})
	if count > 1 {
		return nil, "multiple_challenges"
	}
	return screen, reason
}

// A server-declared binding is required. Never send a code as a password,
// in the URL, or in any other state requested by an unknown page.
func (e *emailChallenge) bind(verify map[string]any) bool {
	if verify["requestId"] != challengeVerifyRequest {
		return false
	}
	args := object(verify["requestedArguments"])
	keys, _ := args["requestedStateKeys"].([]any)
	if len(keys) < 1 || len(keys) > 2 {
		return false
	}
	payload := object(args["payload"])
	id, _ := object(object(e.completion["requestedArguments"])["payload"])["challengeId"].(string)
	if id == "" {
		return false
	}
	var pin, remember string
	emailForm := codeScreenKind(e.screenID) == "email_challenge_screen" || object(payload["emailPinChallengeArgs"]) != nil
	for _, field := range []map[string]any{payload, object(payload["flowData"]), object(payload["emailPinChallengeArgs"])} {
		if v, ok := field["challengeId"]; ok && v != id {
			return false
		}
	}
	for _, item := range keys {
		state := object(item)
		key := object(object(state["key"])["value"])
		name, _ := key["id"].(string)
		if key["$case"] != "id" || name == "" || len(name) > 128 || state["isEncrypted"] == true || (state["namespace"] != nil && state["namespace"] != "MemoryNamespace") {
			return false
		}
		typ := strings.ToLower(name)
		switch {
		case remember == "" && (strings.HasSuffix(typ, "rememberdevice") || strings.HasSuffix(typ, "rememberdevicestatebinding")):
			remember = name
		case emailCodeState.MatchString(name) && pin == "":
			pin = name
		default:
			return false
		}
	}
	if pin == "" || (!emailForm && !strings.HasPrefix(strings.ToLower(pin), "email") && !strings.HasPrefix(strings.ToLower(pin), "mail")) {
		return false
	}
	e.pinKey, e.rememberKey, e.verify = pin, remember, verify
	return true
}

func parseEmailForm(data []byte, screenID string, completion map[string]any) (*emailChallenge, *PasswordLoginDiagnostic) {
	info := &PasswordLoginDiagnostic{PageKind: codeScreenKind(screenID), RequestStage: "email_form", HasCompletion: true, ChallengeScreen: true, ChallengeIssue: "missing_verify_action"}
	var found *emailChallenge
	ambiguous := false
	visitFlightRows(data, func(_ string, value any) {
		visitServerRequests(value, challengeVerifyRequest, 0, func(action map[string]any) {
			candidate := &emailChallenge{screenID: screenID, completion: completion}
			if candidate.bind(action) {
				if found == nil {
					found = candidate
				} else if !reflect.DeepEqual(found.verify, action) {
					ambiguous = true
				}
				return
			}
			info.ActionKinds = []string{"verify"}
			info.ChallengeIssue = "unsupported_binding"
			keys, _ := object(action["requestedArguments"])["requestedStateKeys"].([]any)
			if len(keys) == 0 {
				info.ChallengeIssue = "missing_state_keys"
			}
			for _, st := range keys {
				if len(info.ActionStructure) >= 4 {
					break
				}
				name, _ := object(object(object(st)["key"])["value"])["id"].(string)
				part := "other"
				for _, word := range []string{"remember", "trust", "pin", "code", "otp", "input", "text"} {
					if strings.Contains(strings.ToLower(name), word) {
						part = word
						break
					}
				}
				if object(st)["isEncrypted"] == true {
					part = "encrypted"
				}
				info.ActionStructure = append(info.ActionStructure, part)
			}
		})
	})
	if ambiguous {
		info.ChallengeIssue = "ambiguous_form"
		return nil, info
	}
	if found == nil {
		return nil, info
	}
	return found, nil
}

func (c *PasswordCheckpoint) openEmailChallenge(ctx context.Context, screen, completion map[string]any) error {
	headers := c.client.rscHeaders(c.headers, c.path, "d_flagship3_login")
	if headers == nil {
		return &PasswordLoginError{Kind: PasswordLoginUnsupported, Stage: "bootstrap_headers"}
	}
	data, resp, err := c.openChallengeScreen(ctx, "email_challenge", screen, headers)
	if err != nil {
		return err
	}
	defer clear(data)
	if resp.StatusCode != http.StatusOK {
		return &PasswordLoginError{Kind: PasswordLoginBadResponse, Stage: "email_form", Status: resp.StatusCode}
	}
	e, info := parseEmailForm(data, screen["screenId"].(string), completion)
	if info != nil {
		return &PasswordLoginError{Kind: PasswordLoginUnsupportedChallenge, Stage: "email_form", Status: resp.StatusCode, Diagnostic: info}
	}
	c.email = e
	return nil
}

func (c *PasswordCheckpoint) submitEmailCode(ctx context.Context, code string) (*PasswordLoginSession, error) {
	e := c.email
	headers := c.client.rscHeaders(c.headers, c.path, "d_flagship3_login")
	if headers == nil {
		return nil, &PasswordLoginError{Kind: PasswordLoginUnsupported, Stage: "bootstrap_headers"}
	}
	states := []any{challengeStringState(e.pinKey, code)}
	if e.rememberKey != "" {
		states = append(states, challengeStringState(e.rememberKey, "Unchecked"))
	}
	body, err := marshalLoginAction(e.verify, states, e.screenID)
	if err != nil {
		return nil, &PasswordLoginError{Kind: PasswordLoginUnsupported, Stage: "verify_email"}
	}
	defer clear(body)
	data, resp, err := c.client.request(ctx, "verify_email", http.MethodPost, serverRequestPath(challengeVerifyRequest), body, headers)
	if err != nil {
		return nil, err
	}
	defer clear(data)
	parsed := serverResponse(data)
	if resp.StatusCode == http.StatusOK && parsed != nil && hasStringValue(parsed["response"], "Resolved", 0) {
		return c.completeChallenge(ctx, e.completion, "email_complete")
	}
	failure := &PasswordLoginError{Kind: PasswordLoginRejected, Stage: "verify_email", Status: resp.StatusCode}
	// Retryability must be explicit. A new login is needed for expired attempts.
	visitFlightRows(data, func(id string, value any) {
		if id != "0" || resp.StatusCode != http.StatusOK {
			return
		}
		result := object(object(value)["response"])
		if hasStringValue(result, "Expired", 0) {
			failure.Stage = "email_expired"
			return
		}
		errs, _ := result["errors"].([]any)
		if result["isRetryable"] == true && len(errs) > 0 {
			failure.checkpoint = c
		}
	})
	return nil, failure
}

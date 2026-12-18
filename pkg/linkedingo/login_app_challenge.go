// mautrix-linkedin - A Matrix-LinkedIn puppeting bridge.
// Copyright (C) 2026 Nick Mills-Barrett
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package linkedingo

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"time"

	"github.com/rs/zerolog"
)

const (
	appChallengePageKey       = "d_flagship3_linkedin_app_challenge_start"
	appChallengeRememberState = "linkedInAppChallengerememberDeviceStateBinding"
)

// appChallenge is the in-app approval challenge that LinkedIn shows as an SDUI
// screen instead of a /checkpoint/ page.
type appChallenge struct {
	screen       map[string]any
	completion   map[string]any
	pollInterval time.Duration
	ttl          time.Duration
	expiresAt    time.Time
	status       map[string]any
}

func newAppChallenge(screen, completion map[string]any) *appChallenge {
	payload := object(object(screen["requestedArguments"])["payload"])
	config := object(payload["pollingConfig"])
	interval, _ := config["pollingFrequencyInSeconds"].(float64)
	ttl, _ := config["totalPollingTimeInSeconds"].(float64)
	if ttl < 1 || ttl > 86400 || interval < 1 || interval > ttl {
		return nil
	}
	challengeID, _ := object(payload["flowData"])["challengeId"].(string)
	if challengeID == "" || len(challengeID) > 8192 || object(object(completion["requestedArguments"])["payload"])["challengeId"] != challengeID {
		return nil
	}
	return &appChallenge{
		screen:       screen,
		completion:   completion,
		pollInterval: time.Duration(interval) * time.Second,
		ttl:          time.Duration(ttl) * time.Second,
	}
}

func challengeStringState(key, value string) map[string]any {
	return map[string]any{
		"key":               key,
		"namespace":         "MemoryNamespace",
		"value":             value,
		"originalProtoCase": "stringValue",
		"protoKey": map[string]any{
			"$type": "proto.sdui.Key",
			"value": map[string]any{"$case": "id", "id": key},
		},
	}
}

func appChallengeStates(action map[string]any) ([]any, bool) {
	requested, _ := object(action["requestedArguments"])["requestedStateKeys"].([]any)
	states := make([]any, 0, len(requested))
	for _, item := range requested {
		key := object(object(object(item)["key"])["value"])
		if key["$case"] != "id" || key["id"] != appChallengeRememberState {
			return nil, false
		}
		states = append(states, challengeStringState(appChallengeRememberState, "Unchecked"))
	}
	return states, true
}

func serverResponse(data []byte) map[string]any {
	for row := range bytes.SplitSeq(data, []byte{'\n'}) {
		id, value, ok := bytes.Cut(row, []byte{':'})
		if !ok || string(id) != "0" {
			continue
		}
		var parsed map[string]any
		if json.Unmarshal(value, &parsed) != nil {
			return nil
		}
		response := object(parsed["response"])
		if errs, _ := response["errors"].([]any); response == nil || len(errs) > 0 {
			return nil
		}
		return parsed
	}
	return nil
}

func hasStringValue(value any, want string, depth int) bool {
	if depth > 100 {
		return false
	}
	switch value := value.(type) {
	case map[string]any:
		if value["stringValue"] == want {
			return true
		}
		for _, child := range value {
			if hasStringValue(child, want, depth+1) {
				return true
			}
		}
	case []any:
		for _, child := range value {
			if hasStringValue(child, want, depth+1) {
				return true
			}
		}
	}
	return false
}

func responseTime(resp *http.Response) time.Time {
	now, err := http.ParseTime(resp.Header.Get("Date"))
	if err != nil {
		return time.Now()
	}
	return now
}

func (c *PasswordCheckpoint) appServerRequest(ctx context.Context, stage string, action map[string]any, headers http.Header) (map[string]any, *http.Response, error) {
	states, ok := appChallengeStates(action)
	if !ok {
		return nil, nil, &PasswordLoginError{Kind: PasswordLoginUnsupported, Stage: stage}
	}
	body, err := marshalLoginAction(action, states, appChallengeScreen)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to marshal app challenge request")
		return nil, nil, &PasswordLoginError{Kind: PasswordLoginUnsupported, Stage: stage}
	}
	defer clear(body)
	requestID, _ := action["requestId"].(string)
	data, resp, err := c.client.request(ctx, stage, http.MethodPost, serverRequestPath(requestID), body, headers)
	if err != nil {
		return nil, resp, err
	}
	response := serverResponse(data)
	if resp.StatusCode != http.StatusOK || response == nil {
		return nil, resp, &PasswordLoginError{Kind: PasswordLoginBadResponse, Stage: stage, Status: resp.StatusCode}
	}
	return response, resp, nil
}

func (c *PasswordCheckpoint) openChallengeScreen(ctx context.Context, stage string, screen map[string]any, headers http.Header) ([]byte, *http.Response, error) {
	screenID := screen["screenId"].(string)
	args := maps.Clone(object(screen["requestedArguments"]))
	args["states"] = []any{}
	args["screenId"] = screenID
	args["knownTemplateIds"] = []string{}
	body, err := json.Marshal(map[string]any{"clientArguments": args, "isModal": true})
	if err != nil {
		return nil, nil, &PasswordLoginError{Kind: PasswordLoginUnsupported, Stage: stage}
	}
	defer clear(body)
	path := "/flagship-web/rsc-action/actions/navigation?screenId=" + screenID + "&sduiid=" + screenID
	return c.client.request(ctx, stage, http.MethodPost, path, body, headers)
}

func (c *PasswordCheckpoint) openAppChallenge(ctx context.Context, headers http.Header) error {
	data, resp, err := c.openChallengeScreen(ctx, "app_challenge", c.app.screen, headers)
	if err != nil {
		return err
	}
	var status, shown map[string]any
	visitFlightRows(data, func(_ string, value any) {
		if status == nil {
			status = findServerRequest(value, appChallengeStatusRequest, 0)
		}
		if shown == nil {
			shown = findServerRequest(value, challengeShownRequest, 0)
		}
	})
	if resp.StatusCode != http.StatusOK || status == nil {
		return &PasswordLoginError{Kind: PasswordLoginBadResponse, Stage: "app_challenge", Status: resp.StatusCode}
	}
	c.app.status = status
	c.app.expiresAt = responseTime(resp).Add(c.app.ttl)
	if shown != nil {
		if _, _, err = c.appServerRequest(ctx, "app_challenge_shown", shown, headers); ctx.Err() != nil {
			return context.Cause(ctx)
		} else if err != nil {
			zerolog.Ctx(ctx).Debug().Err(err).Msg("Failed to record LinkedIn app challenge as shown")
		}
	}
	return nil
}

// LinkedIn's web client polls fetchChallengeStatus until it returns a
// verifyChallengeRequest action, then sends the authenticate request from the
// original password response.
func (c *PasswordCheckpoint) waitForAppChallenge(ctx context.Context) (*PasswordLoginSession, error) {
	headers := c.client.rscHeaders(c.headers, c.path, appChallengePageKey)
	if headers == nil {
		return nil, &PasswordLoginError{Kind: PasswordLoginUnsupported, Stage: "bootstrap_headers"}
	}
	if c.app.status == nil {
		if err := c.openAppChallenge(ctx, headers); err != nil {
			return nil, err
		}
	}
	deadline := time.Now().Add(c.app.ttl)
	for {
		if !time.Now().Before(deadline) {
			return nil, &PasswordLoginError{Kind: PasswordLoginRejected, Stage: "app_approval_expired"}
		}
		response, resp, err := c.appServerRequest(ctx, "app_poll", c.app.status, headers)
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		} else if err != nil {
			return nil, err
		}
		if verify := findServerRequest(response, challengeVerifyRequest, 0); verify != nil {
			return c.verifyAppChallenge(ctx, verify, headers)
		}
		now := responseTime(resp)
		if !now.Before(c.app.expiresAt) {
			return nil, &PasswordLoginError{Kind: PasswordLoginRejected, Stage: "app_approval_expired"}
		}
		timer := time.NewTimer(min(c.app.pollInterval, c.app.expiresAt.Sub(now), time.Until(deadline)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, context.Cause(ctx)
		case <-timer.C:
		}
	}
}

func (c *PasswordCheckpoint) verifyAppChallenge(ctx context.Context, verify map[string]any, headers http.Header) (*PasswordLoginSession, error) {
	args := object(object(object(verify["requestedArguments"])["payload"])["linkedInAppChallengeArgs"])
	if args["isRejectedFromExistingDevice"] == true {
		return nil, &PasswordLoginError{Kind: PasswordLoginRejected, Stage: "app_approval_rejected"}
	}
	response, resp, err := c.appServerRequest(ctx, "app_verify", verify, headers)
	if err != nil {
		return nil, err
	} else if !hasStringValue(response, "Resolved", 0) {
		return nil, &PasswordLoginError{Kind: PasswordLoginChallenge, Stage: "app_verify", Status: resp.StatusCode}
	}
	return c.completeChallenge(ctx, c.app.completion, "app_complete")
}

func (c *PasswordCheckpoint) completeChallenge(ctx context.Context, completion map[string]any, stage string) (*PasswordLoginSession, error) {
	body, err := marshalLoginAction(completion, []any{}, "com.linkedin.sdui.flagshipnav.login.Login")
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to marshal challenge completion")
		return nil, &PasswordLoginError{Kind: PasswordLoginUnsupported, Stage: stage}
	}
	return c.client.postAuthentication(ctx, passwordAuthenticationRequest, body, c.headers, stage, c.path)
}

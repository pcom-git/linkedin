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
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const (
	passwordAuthenticationRequest = "com.linkedin.sdui.requests.login.authenticate"
	passwordChallengeRouteRequest = "com.linkedin.sdui.requests.challenges.routeToChallengeRequest"
	appChallengeStatusRequest     = "com.linkedin.sdui.requests.challenges.fetchChallengeStatus"
	challengeVerifyRequest        = "com.linkedin.sdui.requests.challenges.verifyChallengeRequest"
	challengeShownRequest         = "com.linkedin.sdui.requests.trustintervention.recordChallengeShownAuditLog"
	appChallengeScreen            = "com.linkedin.sdui.flagshipnav.trustinterventions.AppChallengeTriggerScreen"
)

func serverRequestPath(requestID string) string {
	return "/flagship-web/rsc-action/actions/server-request?sduiid=" + requestID
}

type loginBinding struct {
	Key       string `json:"key"`
	Namespace string `json:"namespace"`
	Encrypted bool
}

type passwordLoginPage struct {
	Action     map[string]any
	Arguments  map[string]any
	Payload    map[string]any
	ScreenID   string
	Encryption *loginEncryption
}

var errPasswordActionMissing = errors.New("password authentication action was not found")

// parsePasswordLoginPage reads the server's React hydration data as data.
// There can be several login panels, including Google, passkeys and profile-based login.
func parsePasswordLoginPage(body []byte) (*passwordLoginPage, error) {
	var page *passwordLoginPage
	var encryption *loginEncryption
	err := visitLoginHydration(body, func(_ string, value any) {
		if page == nil {
			page = findPasswordAction(value, 0)
		}
		if encryption == nil {
			encryption = findLoginEncryption(value, 0)
		}
	})
	if err != nil {
		return nil, err
	}
	if page == nil {
		return nil, errPasswordActionMissing
	}
	page.Encryption = encryption
	return page, nil
}

func visitLoginHydration(body []byte, visit func(id string, value any)) error {
	tokenizer := html.NewTokenizer(bytes.NewReader(body))
	for {
		switch tokenizer.Next() {
		case html.ErrorToken:
			return errors.New("login bootstrap was not found")
		case html.StartTagToken:
			token := tokenizer.Token()
			if token.Data != "script" {
				continue
			}
			isHydration := false
			for _, attr := range token.Attr {
				isHydration = isHydration || (attr.Key == "id" && attr.Val == "rehydrate-data")
			}
			if !isHydration || tokenizer.Next() != html.TextToken {
				continue
			}
			text := strings.TrimSpace(string(tokenizer.Text()))
			const assignment = "window.__como_rehydration__"
			if !strings.HasPrefix(text, assignment) {
				continue
			}
			text = strings.TrimSpace(strings.TrimPrefix(text, assignment))
			if !strings.HasPrefix(text, "=") {
				continue
			}
			var chunks []string
			decoder := json.NewDecoder(strings.NewReader(strings.TrimSpace(text[1:])))
			if decoder.Decode(&chunks) != nil {
				return errors.New("unsupported login bootstrap")
			}
			// A JSON row may span several transport chunks.
			visitFlightRows([]byte(strings.Join(chunks, "")), visit)
			return nil
		}
	}
}

func visitFlightRows(data []byte, visit func(id string, value any)) {
	for row := range bytes.SplitSeq(data, []byte{'\n'}) {
		id, data, ok := bytes.Cut(row, []byte{':'})
		if !ok {
			continue
		}
		var value any
		if json.Unmarshal(data, &value) != nil {
			continue // Other Flight row types are not action JSON.
		}
		visit(string(id), value)
	}
}

func object(value any) map[string]any {
	obj, _ := value.(map[string]any)
	return obj
}

// After verification, LinkedIn redirects to a login screen with an
// automatic onAppear ServerRequest that exchanges the checkpoint proof.
func parseCheckpointCompletion(body []byte) *passwordLoginPage {
	var page *passwordLoginPage
	_ = visitLoginHydration(body, func(_ string, value any) {
		if page == nil {
			page = findCheckpointCompletion(value, 0)
		}
	})
	return page
}

func findCheckpointCompletion(value any, depth int) *passwordLoginPage {
	if depth > 100 {
		return nil
	}
	switch value := value.(type) {
	case map[string]any:
		screen, _ := value["screenId"].(string)
		if strings.HasPrefix(screen, "com.linkedin.sdui.") {
			actions, _ := object(value["onAppear"])["actions"].([]any)
			for _, item := range actions {
				wrapper := object(item)
				action := object(wrapper["value"])
				args := object(action["requestedArguments"])
				payload := object(args["payload"])
				states, hasStates := args["requestedStateKeys"].([]any)
				validProof := func(key string) bool { return validLoginProof(payload, key) }
				if wrapper["$type"] == "proto.sdui.actions.core.ServerRequest" && action["requestId"] == passwordAuthenticationRequest &&
					payload["authenticationType"] == "AuthenticationType_UNKNOWN" && hasStates && len(states) == 0 &&
					validProof("chpToken") && (validProof("vcd") || (validProof("challengeId") && validProof("encryptedRecognizedDeviceFlag"))) {
					return &passwordLoginPage{Action: action, Arguments: args, Payload: payload, ScreenID: screen}
				}
			}
		}
		for _, child := range value {
			if page := findCheckpointCompletion(child, depth+1); page != nil {
				return page
			}
		}
	case []any:
		for _, child := range value {
			if page := findCheckpointCompletion(child, depth+1); page != nil {
				return page
			}
		}
	}
	return nil
}

func validLoginProof(payload map[string]any, key string) bool {
	value, _ := payload[key].(string)
	return value != "" && len(value) <= 8192 && !strings.HasPrefix(value, "$")
}

// findServerRequest returns the first ServerRequest action value with the given request ID.
func findServerRequest(value any, requestID string, depth int) map[string]any {
	if depth > 100 {
		return nil
	}
	switch value := value.(type) {
	case map[string]any:
		if value["requestId"] == requestID && object(value["requestedArguments"]) != nil {
			return value
		}
		for _, child := range value {
			if action := findServerRequest(child, requestID, depth+1); action != nil {
				return action
			}
		}
	case []any:
		for _, child := range value {
			if action := findServerRequest(child, requestID, depth+1); action != nil {
				return action
			}
		}
	}
	return nil
}

// A page can also contain requests for alternate authentication methods.
// Never select a challenge solely by map iteration order.
func visitServerRequests(v any, requestID string, depth int, fn func(map[string]any)) {
	if depth > 100 {
		return
	}
	switch v := v.(type) {
	case map[string]any:
		if v["requestId"] == requestID && object(v["requestedArguments"]) != nil {
			fn(v)
		}
		for _, item := range v {
			visitServerRequests(item, requestID, depth+1, fn)
		}
	case []any:
		for _, item := range v {
			visitServerRequests(item, requestID, depth+1, fn)
		}
	}
}

func screenChallengeID(action map[string]any) string {
	payload := object(object(action["requestedArguments"])["payload"])
	id, _ := object(payload["flowData"])["challengeId"].(string)
	return id
}

func findChallengeCompletion(actions []any, expected string) map[string]any {
	var found map[string]any
	ambiguous := false
	visitServerRequests(actions, passwordAuthenticationRequest, 0, func(action map[string]any) {
		args := object(action["requestedArguments"])
		payload := object(args["payload"])
		states, hasStates := args["requestedStateKeys"].([]any)
		if payload["authenticationType"] != "AuthenticationType_UNKNOWN" || !hasStates || len(states) != 0 ||
			!validLoginProof(payload, "chpToken") || !validLoginProof(payload, "challengeId") ||
			(expected != "" && payload["challengeId"] != expected) {
			return
		}
		if found == nil {
			found = action
		} else if !reflect.DeepEqual(action, found) {
			ambiguous = true
		}
	})
	if ambiguous {
		return nil
	}
	return found
}

func findAppChallengeScreen(actions []any) map[string]any {
	for _, item := range actions {
		wrapper := object(item)
		screen := object(object(object(wrapper["value"])["content"])["screen"])
		flowData := object(object(object(screen["requestedArguments"])["payload"])["flowData"])
		if wrapper["$type"] == "proto.sdui.actions.core.Navigate" && screen["screenId"] == appChallengeScreen && isInlineText(flowData["challengeId"]) {
			return screen
		}
	}
	return nil
}

func findPasswordAction(value any, depth int) *passwordLoginPage {
	if depth > 100 {
		return nil
	}
	switch value := value.(type) {
	case map[string]any:
		args := object(value["requestedArguments"])
		payload := object(args["payload"])
		if value["requestId"] == passwordAuthenticationRequest && payload["authenticationType"] == "AuthenticationType_PASSWORD" && payload["isLoginWithProfile"] == false {
			page := &passwordLoginPage{
				Action:    value,
				Arguments: args,
				Payload:   payload,
				ScreenID:  "com.linkedin.sdui.flagshipnav.login.Login",
			}
			if _, err := page.binding("identifier"); err == nil {
				if _, err = page.binding("password"); err == nil {
					return page
				}
			}
		}
		for _, child := range value {
			if result := findPasswordAction(child, depth+1); result != nil {
				return result
			}
		}
	case []any:
		for _, child := range value {
			if result := findPasswordAction(child, depth+1); result != nil {
				return result
			}
		}
	}
	return nil
}

func (p *passwordLoginPage) binding(name string) (loginBinding, error) {
	value := object(p.Payload[name])
	key, _ := value["key"].(string)
	namespace, _ := value["namespace"].(string)
	if key == "" || len(key) > 128 || namespace != "MemoryNamespace" {
		return loginBinding{}, errors.New("unsupported password login field binding")
	}
	encrypted, _ := value["isEncrypted"].(bool)
	requested, _ := p.Arguments["requestedStateKeys"].([]any)
	for _, item := range requested {
		state := object(item)
		stateKey := object(object(state["key"])["value"])
		if stateKey["$case"] == "id" && stateKey["id"] == key && state["isEncrypted"] == true {
			encrypted = true
		}
	}
	return loginBinding{Key: key, Namespace: namespace, Encrypted: encrypted}, nil
}

func (p *passwordLoginPage) request(identifier, password string) ([]byte, error) {
	states := make([]any, 0, 4)
	for _, field := range []struct{ name, value string }{
		{"rememberMeOptInCheckboxState", "Checked"},
		{"apfc", ""},
		{"identifier", identifier},
		{"password", password},
	} {
		binding, err := p.binding(field.name)
		if err != nil {
			return nil, err
		}
		if binding.Encrypted {
			field.value, err = p.Encryption.encrypt(field.value)
			if err != nil {
				return nil, err
			}
		}
		state := map[string]any{
			"key":               binding.Key,
			"namespace":         binding.Namespace,
			"value":             field.value,
			"originalProtoCase": "stringValue",
			"protoKey": map[string]any{
				"$type": "proto.sdui.Key",
				"value": map[string]any{
					"$case": "id",
					"id":    binding.Key,
				},
			},
		}
		if field.name == "apfc" {
			state["value"] = ""
			delete(state, "originalProtoCase")
		}
		states = append(states, state)
	}
	return marshalLoginAction(p.Action, states, p.ScreenID)
}

func marshalLoginAction(action map[string]any, states []any, screenID string) ([]byte, error) {
	args := maps.Clone(object(action["requestedArguments"]))
	args["states"] = states
	args["screenId"] = screenID
	args["knownTemplateIds"] = []string{}
	return json.Marshal(map[string]any{
		"requestId":          action["requestId"],
		"serverRequest":      action,
		"states":             states,
		"requestedArguments": args,
	})
}

type passwordLoginResponse struct {
	RejectionPage       string         `json:"-"`
	ChallengeRoute      map[string]any `json:"-"`
	AppChallenge        map[string]any `json:"-"`
	ChallengeCompletion map[string]any `json:"-"`
	Response            *struct {
		Errors           []json.RawMessage `json:"errors"`
		IsRetryable      bool              `json:"isRetryable"`
		CompletionAction struct {
			Actions []struct {
				Type  string `json:"$type"`
				Value struct {
					Content struct {
						NewComponent any `json:"newComponent"`
						URL          struct {
							URLValue struct {
								URL string `json:"url"`
							} `json:"urlValue"`
						} `json:"url"`
					} `json:"content"`
				} `json:"value"`
			} `json:"actions"`
		} `json:"completionAction"`
	} `json:"response"`
}

func parsePasswordLoginResponse(body []byte) (*passwordLoginResponse, error) {
	for line := range bytes.SplitSeq(body, []byte{'\n'}) {
		id, data, found := bytes.Cut(line, []byte{':'})
		if !found || string(id) != "0" {
			continue
		}
		var result passwordLoginResponse
		err := json.Unmarshal(data, &result)
		if err != nil {
			return nil, fmt.Errorf("failed to parse login response: %w", err)
		} else if result.Response == nil {
			return nil, fmt.Errorf("login response doesn't have envelope")
		}
		// Never expose arbitrary provider text as a rejection reason. A generic
		// error or inline notice alone doesn't establish incorrect credentials.
		if len(result.Response.Errors) > 0 {
			result.RejectionPage = "authentication_errors"
		} else {
			for _, action := range result.Response.CompletionAction.Actions {
				if action.Type != "proto.sdui.actions.core.ReplaceComponent" {
					continue
				}
				feedback := inlineLoginFeedback(action.Value.Content.NewComponent, false, 0)
				if feedback != "" {
					result.RejectionPage = feedback
				}
				if feedback == "credential_error" {
					break
				}
			}
		}
		result.ChallengeRoute, result.AppChallenge, result.ChallengeCompletion = findChallengeActions(data)
		return &result, nil
	}
	return nil, errors.New("login response record was not found")
}

// Certain errors are reported inline in the hydration data, rather than as a top-level error.
func inlineLoginFeedback(value any, feedback bool, depth int) string {
	if depth > 100 {
		return ""
	}
	kind := ""
	visit := func(child any) bool {
		childKind := inlineLoginFeedback(child, feedback, depth+1)
		if childKind != "" {
			kind = childKind
		}
		return kind == "credential_error"
	}
	switch value := value.(type) {
	case map[string]any:
		feedback = feedback || object(value["viewTrackingSpecs"])["viewName"] == "identifier-password-inline-feedback"
		if children, _ := object(value["textProps"])["children"].([]any); feedback && slices.ContainsFunc(children, isInlineText) {
			kind = "login_feedback"
		}
		for _, child := range value {
			if visit(child) {
				break
			}
		}
	case []any:
		for _, child := range value {
			if visit(child) {
				break
			}
		}
	case string:
		if feedback && value == "Wrong email or password." {
			return "credential_error"
		}
	}
	return kind
}

func isInlineText(value any) bool {
	text, _ := value.(string)
	return strings.TrimSpace(text) != "" && !strings.HasPrefix(text, "$")
}

func findChallengeActions(data []byte) (route, appScreen, appCompletion map[string]any) {
	var raw struct {
		Response struct {
			CompletionAction struct {
				Actions []any `json:"actions"`
			} `json:"completionAction"`
		} `json:"response"`
	}
	if json.Unmarshal(data, &raw) != nil {
		return nil, nil, nil
	}
	actions := raw.Response.CompletionAction.Actions
	for _, item := range actions {
		wrapper := object(item)
		action := object(wrapper["value"])
		flowData := object(object(object(action["requestedArguments"])["payload"])["flowData"])
		if wrapper["$type"] == "proto.sdui.actions.core.ServerRequest" && action["requestId"] == passwordChallengeRouteRequest && isInlineText(flowData["challengeId"]) {
			route = action
			break
		}
	}
	return route, findAppChallengeScreen(actions), findChallengeCompletion(actions, screenChallengeID(route))
}

// challengeNavigation finds an unambiguous same-origin checkpoint URL inside a
// Navigate action, including values referenced by Flight rows. No other action
// or destination is followed.
func (c *PasswordLoginClient) challengeNavigation(body []byte) *url.URL {
	rows := make(map[string]any)
	visitFlightRows(body, func(id string, value any) { rows[id] = value })
	actions, _ := object(object(object(rows["0"])["response"])["completionAction"])["actions"].([]any)
	candidates := make(map[string]*url.URL)
	var walk func(any, int, map[string]bool)
	walk = func(value any, depth int, seen map[string]bool) {
		if depth > 24 {
			return
		}
		switch v := value.(type) {
		case map[string]any:
			for _, child := range v {
				walk(child, depth+1, seen)
			}
		case []any:
			for _, child := range v {
				walk(child, depth+1, seen)
			}
		case string:
			if strings.HasPrefix(v, "$") {
				id := strings.TrimPrefix(strings.TrimPrefix(v, "$"), "L")
				if !seen[id] && rows[id] != nil {
					seen[id] = true
					walk(rows[id], depth+1, seen)
				}
				return
			}
			parsed, err := url.Parse(v)
			if err != nil || parsed.User != nil || parsed.Host != "" && !parsed.IsAbs() || parsed.IsAbs() && !c.sameOrigin(parsed) {
				return
			}
			if strings.HasPrefix(parsed.Path, "/checkpoint/") {
				candidates[parsed.RequestURI()] = parsed
			}
		}
	}
	for _, action := range actions {
		if object(action)["$type"] == "proto.sdui.actions.core.Navigate" {
			walk(action, 0, make(map[string]bool))
		}
	}
	if len(candidates) != 1 {
		return nil
	}
	for _, candidate := range candidates {
		return candidate
	}
	return nil
}

// challengeScreenURLKind reports only a fixed category, never the URL or query.
func (c *PasswordLoginClient) challengeScreenURLKind(body []byte) string {
	result := "absent"
	visitFlightRows(body, func(id string, value any) {
		if id != "0" {
			return
		}
		actions, _ := object(object(object(value)["response"])["completionAction"])["actions"].([]any)
		for _, item := range actions {
			action := object(item)
			if action["$type"] != "proto.sdui.actions.core.Navigate" {
				continue
			}
			screen := object(object(object(action["value"])["content"])["screen"])
			raw, ok := screen["url"].(string)
			if !ok {
				continue
			}
			if raw == "" {
				result = "empty"
				return
			}
			if strings.HasPrefix(raw, "$") {
				result = "reference"
				return
			}
			u, err := url.Parse(raw)
			if err != nil || u.User != nil {
				result = "invalid"
				return
			}
			if u.IsAbs() && !c.sameOrigin(u) {
				result = "external_or_custom_scheme"
				return
			}
			if u.Host != "" && !u.IsAbs() {
				result = "network_relative"
				return
			}
			switch {
			case strings.HasPrefix(u.Path, "/checkpoint/"):
				result = "checkpoint"
			case strings.HasPrefix(u.Path, "/flagship-web/"):
				result = "flagship_web"
			case u.Path == "/login" || u.Path == "/login/":
				result = "login"
			case strings.HasPrefix(u.Path, "/uas/"):
				result = "uas"
			case strings.HasPrefix(u.Path, "/"):
				result = "other_absolute_path"
			default:
				result = "relative_path"
			}
			return
		}
	})
	return result
}

// An SDUI challenge screen has no usable URL; it requires a separate screen
// protocol, and must not be mistaken for a completed or actionable checkpoint.
func hasChallengeScreen(body []byte) bool {
	found := false
	visitFlightRows(body, func(id string, value any) {
		if id != "0" {
			return
		}
		actions, _ := object(object(object(value)["response"])["completionAction"])["actions"].([]any)
		for _, item := range actions {
			action := object(item)
			if action["$type"] != "proto.sdui.actions.core.Navigate" {
				continue
			}
			screen := object(object(object(action["value"])["content"])["screen"])
			flow := object(object(object(screen["requestedArguments"])["payload"])["flowData"])
			if isInlineText(flow["challengeId"]) {
				found = true
				return
			}
		}
	})
	return found
}

// safeLoginActionStructure describes protocol keys and value types only. No
// response values, URLs, unknown keys or Flight row identifiers are emitted.
func safeLoginActionStructure(body []byte) []string {
	allowed := map[string]bool{"$type": true, "$value": true, "$case": true, "value": true, "content": true, "url": true, "urlValue": true, "destination": true, "target": true, "navigation": true, "navigate": true, "navigateValue": true, "navigationContext": true, "action": true, "actions": true, "navigationAction": true, "payload": true, "requestedArguments": true, "flowData": true, "challengeId": true, "requestId": true, "uri": true, "path": true, "newComponent": true, "route": true, "redirectUrl": true, "redirect": true, "navigateTo": true, "navigateAction": true, "openUrl": true, "targetUrl": true, "webUrl": true, "link": true, "href": true, "deeplink": true, "deepLink": true, "navigationTarget": true, "navigateToUrl": true, "destinationUrl": true, "screen": true, "params": true, "parameters": true, "data": true, "details": true}
	var rows []string
	visitFlightRows(body, func(id string, value any) {
		if id != "0" {
			return
		}
		actions, _ := object(object(object(value)["response"])["completionAction"])["actions"].([]any)
		var walk func(any, string, int)
		walk = func(v any, path string, depth int) {
			if depth > 7 || len(rows) >= 100 {
				return
			}
			switch v := v.(type) {
			case map[string]any:
				keys := make([]string, 0, len(v))
				for k := range v {
					if allowed[k] {
						keys = append(keys, k)
					}
				}
				slices.Sort(keys)
				for _, k := range keys {
					walk(v[k], path+"."+k, depth+1)
				}
			case []any:
				rows = append(rows, path+"=array")
				for _, item := range v {
					walk(item, path+"[]", depth+1)
				}
			case string:
				kind := "string"
				if strings.HasPrefix(v, "$") {
					kind = "reference"
				}
				rows = append(rows, path+"="+kind)
			case nil:
				rows = append(rows, path+"=null")
			default:
				rows = append(rows, path+"=scalar")
			}
		}
		for i, action := range actions {
			if i >= 8 {
				break
			}
			walk(action, fmt.Sprintf("action%d", i), 0)
		}
	})
	return rows
}

type loginEncryption struct {
	PublicKey string
	Salt      string
	TokenTTL  float64
	Observed  time.Time
}

func findLoginEncryption(value any, depth int) *loginEncryption {
	if depth > 100 {
		return nil
	}
	switch value := value.(type) {
	case map[string]any:
		key, hasKey := value["rsaPublicKey"].(string)
		salt, hasSalt := value["encryptionSalt"].(string)
		if hasKey && hasSalt {
			ttl, _ := value["tokenTtlMs"].(float64)
			return &loginEncryption{PublicKey: key, Salt: salt, TokenTTL: ttl, Observed: time.Now()}
		}
		for _, child := range value {
			if encryption := findLoginEncryption(child, depth+1); encryption != nil {
				return encryption
			}
		}
	case []any:
		for _, child := range value {
			if encryption := findLoginEncryption(child, depth+1); encryption != nil {
				return encryption
			}
		}
	}
	return nil
}

var errUnsupportedLoginEncryption = errors.New("unsupported login field encryption")

func (e *loginEncryption) encrypt(value string) (string, error) {
	if e == nil {
		return "", errUnsupportedLoginEncryption
	}
	der, err := base64.StdEncoding.DecodeString(e.PublicKey)
	if err != nil {
		return "", fmt.Errorf("%w: failed to decode base64: %w", errUnsupportedLoginEncryption, err)
	}
	parsed, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return "", fmt.Errorf("%w: failed to parse pkix: %w", errUnsupportedLoginEncryption, err)
	}
	key, ok := parsed.(*rsa.PublicKey)
	if !ok || key.N.BitLen() != 2048 {
		return "", fmt.Errorf("%w: unexpected bit length", errUnsupportedLoginEncryption)
	}
	salt, err := base64.StdEncoding.DecodeString(e.Salt)
	if err != nil {
		return "", fmt.Errorf("%w: failed to decode salt: %w", errUnsupportedLoginEncryption, err)
	} else if len(salt) != 8 {
		return "", fmt.Errorf("%w: unexpected salt length %d", errUnsupportedLoginEncryption, len(salt))
	}
	if e.TokenTTL > 0 && !e.Observed.IsZero() {
		elapsed := time.Since(e.Observed).Milliseconds()
		serverTime := binary.BigEndian.Uint64(salt)
		if serverTime != 0 && elapsed > 0 {
			binary.BigEndian.PutUint64(salt, serverTime+uint64(elapsed))
		}
	}
	plaintext := make([]byte, 8+len(value))
	copy(plaintext, salt)
	copy(plaintext[8:], value)
	ciphertext, err := rsa.EncryptOAEP(sha1.New(), rand.Reader, key, plaintext, nil)
	if err != nil {
		return "", fmt.Errorf("%w: failed to encrypt: %w", errUnsupportedLoginEncryption, err)
	} else if len(ciphertext) != 256 {
		return "", fmt.Errorf("%w: unexpected ciphertext length %d", errUnsupportedLoginEncryption, len(ciphertext))
	}
	token := append([]byte{1, 1}, ciphertext...)
	return base64.RawURLEncoding.EncodeToString(token), nil
}

// Report only a fixed screen family. A name alone cannot establish which
// action the member can take or whether a usable challenge is pending.
func challengeScreenKind(body []byte) string {
	kind := "other_challenge_screen"
	visitFlightRows(body, func(id string, value any) {
		if id != "0" {
			return
		}
		actions, _ := object(object(object(value)["response"])["completionAction"])["actions"].([]any)
		for _, item := range actions {
			action := object(item)
			if action["$type"] != "proto.sdui.actions.core.Navigate" {
				continue
			}
			screen := object(object(object(action["value"])["content"])["screen"])
			name, _ := screen["screenId"].(string)
			if !strings.HasPrefix(name, "com.linkedin.sdui.") {
				continue
			}
			switch {
			case name == appChallengeScreen:
				kind = "app_challenge_screen"
			case codeScreenKind(name) != "":
				kind = codeScreenKind(name)
			case strings.Contains(name, "Email"):
				kind = "email_challenge_screen"
			case strings.Contains(name, "Sms") || strings.Contains(name, "SMS"):
				kind = "sms_challenge_screen"
			case strings.Contains(name, "Pin") || strings.Contains(name, "Code"):
				kind = "code_challenge_screen"
			}
		}
	})
	return kind
}

// mautrix-linkedin - A Matrix-LinkedIn puppeting bridge.
// Copyright (C) 2025 Sumner Evans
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
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"go.mau.fi/util/exerrors"
	"go.mau.fi/util/jsontime"
)

const (
	realtimeMinBackoff   = 2 * time.Second
	realtimeMaxBackoff   = 5 * time.Minute
	realtimeStableUptime = time.Minute

	realtimeHandshakeTimeout         = 30 * time.Second
	realtimeHeartbeatTimeout         = 15 * time.Second
	realtimeHeartbeatInterval        = time.Minute
	realtimeHeartbeatFailureLimit    = 2
	realtimeHeartbeatRejectionWindow = 5 * time.Minute
)

var errHeartbeatRejected = errors.New("heartbeat rejected")
var errHeartbeatUnavailable = errors.New("no successful heartbeat on this stream")
var errHandshakeTimeout = fmt.Errorf("realtime handshake: %w", context.DeadlineExceeded)
var errRealtimeStreamRead = errors.New("failed to read realtime stream")

//go:embed x-li-recipe-map.json
var realtimeRecipeMapJSON []byte

//go:embed x-li-query-map.json
var realtimeQueryMapJSON []byte

var realtimeRecipeMap, realtimeQueryMap string

func init() {
	var x any
	exerrors.PanicIfNotNil(json.Unmarshal(realtimeRecipeMapJSON, &x))
	realtimeRecipeMap = string(exerrors.Must(json.Marshal(x)))
	exerrors.PanicIfNotNil(json.Unmarshal(realtimeQueryMapJSON, &x))
	realtimeQueryMap = string(exerrors.Must(json.Marshal(x)))
}

type RealtimeEvent struct {
	Heartbeat        *Heartbeat        `json:"com.linkedin.realtimefrontend.Heartbeat,omitempty"`
	ClientConnection *ClientConnection `json:"com.linkedin.realtimefrontend.ClientConnection,omitempty"`
	DecoratedEvent   *DecoratedEvent   `json:"com.linkedin.realtimefrontend.DecoratedEvent,omitempty"`
}

type Heartbeat struct{}

type ClientConnection struct {
	ID     uuid.UUID `json:"id"`
	SessID uuid.UUID `json:"-"`
	// Reconnected marks the first ready event of a new stream after a
	// previously ready stream ended in this RealtimeConnect loop.
	Reconnected bool `json:"-"`
}

type DecoratedEvent struct {
	RawJSON      json.RawMessage       `json:"-"`
	Topic        URN                   `json:"topic,omitempty"`
	LeftServerAt jsontime.UnixMilli    `json:"leftServerAt,omitempty"`
	ID           string                `json:"id,omitempty"`
	Payload      DecoratedEventPayload `json:"payload,omitempty"`
}

// UnmarshalJSON keeps the original event for diagnosing unknown upstream fields.
// RawJSON is excluded when the event is marshaled for consumers.
func (e *DecoratedEvent) UnmarshalJSON(data []byte) error {
	type plain DecoratedEvent
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*e = DecoratedEvent(v)
	e.RawJSON = append(json.RawMessage(nil), data...)
	return nil
}

type DecoratedEventPayload struct {
	Data DecoratedEventData `json:"data,omitempty"`
}

type DecoratedEventData struct {
	Type                        string                    `json:"_type,omitempty"`
	DecoratedConversation       *DecoratedConversation    `json:"doDecorateConversationMessengerRealtimeDecoration,omitempty"`
	DecoratedConversationDelete *DecoratedConversation    `json:"doDecorateConversationDeleteMessengerRealtimeDecoration,omitempty"`
	DecoratedMessage            *DecoratedMessage         `json:"doDecorateMessageMessengerRealtimeDecoration,omitempty"`
	DecoratedTypingIndicator    *DecoratedTypingIndicator `json:"doDecorateTypingIndicatorMessengerRealtimeDecoration,omitempty"`
	DecoratedSeenReceipt        *DecoratedSeenReceipt     `json:"doDecorateSeenReceiptMessengerRealtimeDecoration,omitempty"`
	DecoratedReactionSummary    *DecoratedReactionSummary `json:"doDecorateRealtimeReactionSummaryMessengerRealtimeDecoration,omitempty"`
}

func (c *Client) RealtimeConnect(ctx context.Context) error {
	log := zerolog.Ctx(ctx).With().
		Str("loop", "realtime_connect").
		Str("page_instance", c.pageInstance).
		Logger()
	ctx, c.realtimeCancelFn = context.WithCancel(log.WithContext(ctx))

	c.realtimeWaitGroup.Add(1)
	go func() {
		defer c.realtimeWaitGroup.Done()
		c.realtimeConnectLoop(ctx)
	}()

	return nil
}

// Limit a single heartbeat without setting a deadline on the event stream.
func (c *Client) sendRealtimeHeartbeat(ctx context.Context, userURN string, isFirst bool) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, realtimeHeartbeatTimeout)
	defer cancel()
	resp, err := c.newAuthedRequest(http.MethodPost, linkedInRealtimeHeartbeatURL).
		WithQueryParam("action", "sendHeartbeat").
		WithHeader("accept", "*/*").
		WithContentType(contentTypePlaintextUTF8).
		WithCSRF().
		WithHeader("origin", "https://www.linkedin.com").
		WithHeader("Priority", "u=1, i").
		WithXLIHeaders().
		WithJSONPayload(map[string]any{
			"isFirstHeartbeat":  isFirst,
			"isLastHeartbeat":   false,
			"realtimeSessionId": c.realtimeSessionID.String(),
			"mpName":            "voyager-web",
			"mpVersion":         c.serviceVersion,
			"clientId":          "voyager-web",
			"actorUrn":          userURN,
			"contextUrns":       []string{userURN},
		}).
		WithoutSessionCheck().
		DoRaw(ctx)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

func (c *Client) runHeartbeatsLoop(ctx context.Context, stopStream context.CancelCauseFunc) {
	isFirst := true
	hadSuccess := false
	failures := 0
	userURN := c.userEntityURN.WithPrefix("urn", "li", "fsd_profile").String()

	log := zerolog.Ctx(ctx).With().Str("user_urn", userURN).Logger()
	log.Info().Msg("Starting heartbeats loop")
	defer log.Info().Msg("Exited heartbeats loop")

	for {
		log.Debug().Stringer("realtime_session_id", c.realtimeSessionID).Msg("Sending heartbeat")

		status, err := c.sendRealtimeHeartbeat(ctx, userURN, isFirst)
		var networkErr net.Error
		timedOut := errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkErr) && networkErr.Timeout())
		switch {
		case ctx.Err() != nil:
			return
		case status == http.StatusUnauthorized:
			// Keep authentication rejection separate from transient failures.
			stopStream(fmt.Errorf("%w: %w", errHeartbeatRejected, &ResponseError{StatusCode: status}))
			return
		case err != nil && !timedOut:
			// A broken transport does not need another probe.
			stopStream(fmt.Errorf("failed to send heartbeat: %w", err))
			return
		case status >= 200 && status < 300:
			hadSuccess = true
			failures = 0
		default:
			failures++
			log.Warn().Int("status", status).Int("consecutive_failures", failures).Msg("Realtime heartbeat failed")
			if failures >= realtimeHeartbeatFailureLimit {
				if err == nil {
					err = &ResponseError{StatusCode: status}
				}
				if !hadSuccess {
					err = fmt.Errorf("%w: %w", errHeartbeatUnavailable, err)
				}
				stopStream(fmt.Errorf("consecutive realtime heartbeat failures: %w", err))
				return
			}
		}

		isFirst = false
		select {
		case <-ctx.Done():
			log.Info().Msg("Heartbeats loop canceled")
			return
		case <-time.After(realtimeHeartbeatInterval):
		}
	}
}

func (c *Client) realtimeConnectLoop(ctx context.Context) {
	log := zerolog.Ctx(ctx)
	log.Info().Msg("Starting realtime connection loop")
	defer log.Info().Msg("Exited realtime connection loop")

	backoff := realtimeMinBackoff
	var lastHeartbeatRejection time.Time
	var hadReadyStream bool

	// Continually reconnect to the realtime connection endpoint until the context is done
	for {
		uptime, err := c.readRealtimeStream(ctx, hadReadyStream)
		// Include normal EOFs. Failed handshakes must not erase a pending recovery.
		if c.realtimeConnected.Swap(false) {
			hadReadyStream = true
		}
		if ctx.Err() != nil || !c.IsLoggedIn() {
			return
		}
		// Two failed heartbeats span at least a minute even on a broken stream.
		// Preserve backoff if this connection never completed a heartbeat.
		stable := uptime >= realtimeStableUptime && !errors.Is(err, errHeartbeatUnavailable)
		if stable {
			backoff = realtimeMinBackoff
		}
		if errors.Is(err, errHeartbeatRejected) {
			if !lastHeartbeatRejection.IsZero() && time.Since(lastHeartbeatRejection) < realtimeHeartbeatRejectionWindow {
				c.onAuthRejected(ctx, err)
				return
			}
			lastHeartbeatRejection = time.Now()
			c.realtimeSessionID = uuid.New()
		}
		if stable && errors.Is(err, errRealtimeStreamRead) {
			log.Info().
				Err(err).
				Stringer("realtime_session_id", c.realtimeSessionID).
				Msg("Realtime stream closed")
		} else {
			c.handlers.onTransientDisconnect(ctx, err)
		}

		select {
		case <-time.After(backoff/2 + rand.N(backoff/2)):
		case <-ctx.Done():
			return
		}
		backoff = min(backoff*2, realtimeMaxBackoff)
	}
}

// readRealtimeStream connects to the realtime stream and dispatches its events until it ends, returning how long
// the stream was open and why it ended.
func (c *Client) readRealtimeStream(ctx context.Context, hadReadyStream bool) (time.Duration, error) {
	log := zerolog.Ctx(ctx)
	streamCtx, stopStream := context.WithCancelCause(ctx)
	defer stopStream(nil)
	// Cover both HTTP setup and the first ClientConnection event. A deadline
	// on the request itself would also close an otherwise healthy stream.
	handshake := time.AfterFunc(realtimeHandshakeTimeout, func() { stopStream(errHandshakeTimeout) })
	defer handshake.Stop()

	realtimeResp, err := c.newAuthedRequest(http.MethodGet, linkedInRealtimeConnectURL).
		WithQueryParam("rc", "1").
		WithCSRF().
		WithRealtimeConnectHeaders().
		WithHeader("Accept", contentTypeTextEventStream).
		DoRaw(streamCtx)
	if err != nil {
		if streamCtx.Err() != nil {
			return 0, context.Cause(streamCtx)
		}
		return 0, fmt.Errorf("failed to connect: %w", err)
	}
	defer realtimeResp.Body.Close()

	switch realtimeResp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusFound:
		err = fmt.Errorf("failed to connect: %w", &ResponseError{StatusCode: realtimeResp.StatusCode})
		c.onAuthRejected(ctx, err)
		return 0, err
	case http.StatusBadRequest:
		log.Warn().Msg("Got 400 on connect, resetting realtime session ID")
		c.realtimeSessionID = uuid.New()
		fallthrough
	default:
		return 0, fmt.Errorf("failed to connect: %w", &ResponseError{StatusCode: realtimeResp.StatusCode})
	}

	connectedAt := time.Now()
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		c.runHeartbeatsLoop(streamCtx, stopStream)
	}()
	// Do not rotate the session ID or open another stream while the old
	// heartbeat can still access the previous session.
	defer func() {
		stopStream(nil)
		<-heartbeatDone
	}()

	log.Info().Stringer("realtime_session_id", c.realtimeSessionID).Msg("Reading realtime stream")
	reader := bufio.NewReader(realtimeResp.Body)
	for {
		line, err := reader.ReadBytes('\n')
		if streamCtx.Err() != nil {
			return time.Since(connectedAt), context.Cause(streamCtx)
		} else if err != nil {
			return time.Since(connectedAt), fmt.Errorf("%w: %w", errRealtimeStreamRead, err)
		}

		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}

		var realtimeEvent RealtimeEvent
		// SSE permits both "data: {...}" and "data:{...}".
		data := bytes.TrimSpace(line[len("data:"):])
		if len(data) == 0 {
			continue
		}
		if err = json.Unmarshal(data, &realtimeEvent); err != nil {
			return time.Since(connectedAt), fmt.Errorf("failed to unmarshal realtime event: %w", err)
		}

		if conn := realtimeEvent.ClientConnection; conn != nil {
			first := !c.realtimeConnected.Load()
			if first && !handshake.Stop() {
				// The timeout won the race with the handshake. Never report ready.
				return time.Since(connectedAt), errHandshakeTimeout
			}
			conn.Reconnected = first && hadReadyStream
		}
		c.dispatchRealtimeEvent(ctx, realtimeEvent)
	}
}

func (c *Client) dispatchRealtimeEvent(ctx context.Context, realtimeEvent RealtimeEvent) {
	defer func() {
		if err := recover(); err != nil {
			zerolog.Ctx(ctx).
				Err(fmt.Errorf("%v", err)).
				Bytes(zerolog.ErrorStackFieldName, debug.Stack()).
				Type("event_type", realtimeEvent).
				Msg("Panic in event handler")
		}
	}()

	log := zerolog.Ctx(ctx)
	switch {
	case realtimeEvent.Heartbeat != nil:
		log.Trace().Msg("Received heartbeat")
		c.handlers.onHeartbeat(ctx)
	case realtimeEvent.ClientConnection != nil:
		log.Info().Msg("Client connected")
		c.realtimeConnected.Store(true)
		realtimeEvent.ClientConnection.SessID = c.realtimeSessionID
		c.handlers.onClientConnection(ctx, realtimeEvent.ClientConnection)
	case realtimeEvent.DecoratedEvent != nil:
		log.Debug().
			Stringer("topic", realtimeEvent.DecoratedEvent.Topic).
			Str("payload_type", realtimeEvent.DecoratedEvent.Payload.Data.Type).
			Msg("Received decorated event")
		c.handlers.onDecoratedEvent(ctx, realtimeEvent.DecoratedEvent)
	}
}

func (c *Client) RealtimeDisconnect() {
	if c.realtimeCancelFn != nil {
		c.realtimeCancelFn()
	}
	c.realtimeWaitGroup.Wait()
}

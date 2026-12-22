package linkedingo

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

// A silent stream stays open until the transport is cancelled. Returning EOF
// here would exercise the normal disconnect path instead of the timeout.
type silentRealtimeBody struct{ ctx context.Context }

func (s silentRealtimeBody) Read([]byte) (int, error) {
	<-s.ctx.Done()
	return 0, s.ctx.Err()
}

func openRealtimeStream(r *http.Request, lines string) *http.Response {
	resp := voyagerReply("")
	resp.Body = io.NopCloser(io.MultiReader(strings.NewReader(lines), silentRealtimeBody{r.Context()}))
	return resp
}

// Use the same connection ID on every stream. The upstream IDs can be reused
// and the realtime session ID normally survives a reconnect.
const readyLine = "data:" + `{"com.linkedin.realtimefrontend.ClientConnection":{"id":"00000000-0000-0000-0000-000000000001","Reconnected":true}}` + "\n\n"

func TestRealtimeReconnectAfterReadyStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts, disconnects, rejections int
		var flags []bool
		client := postTestClient(func(r *http.Request) (*http.Response, error) {
			if r.URL.Query().Get("action") == "sendHeartbeat" {
				return voyagerReply(""), nil
			}
			attempts++
			switch attempts {
			case 1, 3:
				// EOF before ready, both before and after the first successful stream.
				return voyagerReply(""), nil
			case 2, 4, 5:
				return voyagerReply(readyLine + readyLine), nil
			default:
				resp := voyagerReply("")
				resp.StatusCode = http.StatusUnauthorized
				return resp, nil
			}
		})
		client.handlers = Handlers{
			ClientConnection: func(_ context.Context, conn *ClientConnection) {
				if !client.IsRealtimeConnected() {
					t.Error("connection handler ran before stream was ready")
				}
				flags = append(flags, conn.Reconnected)
				if len(flags) == 1 {
					// Stable EOF skips TransientDisconnect, but still needs a recovery.
					time.Sleep(realtimeStableUptime)
				}
			},
			TransientDisconnect: func(context.Context, error) { disconnects++ },
			BadCredentials:      func(context.Context, error) { rejections++ },
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
		defer cancel()
		if err := client.RealtimeConnect(ctx); err != nil {
			t.Fatal(err)
		}
		client.realtimeWaitGroup.Wait()
		want := []bool{false, false, true, false, true, false}
		if !slices.Equal(flags, want) || attempts != 6 || disconnects != 4 || rejections != 1 || client.IsRealtimeConnected() {
			t.Fatalf("recovery flags=%v attempts=%d transient=%d rejected=%d", flags, attempts, disconnects, rejections)
		}
	})
}

func TestRealtimeExplicitRestartStartsFresh(t *testing.T) {
	client := postTestClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("action") == "sendHeartbeat" {
			return voyagerReply(""), nil
		}
		return voyagerReply(readyLine), nil
	})
	for range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		called := false
		client.handlers.ClientConnection = func(_ context.Context, conn *ClientConnection) {
			if conn.Reconnected {
				t.Error("explicit connect was marked as reconnect")
			}
			called = true
			cancel()
		}
		if err := client.RealtimeConnect(ctx); err != nil {
			cancel()
			t.Fatal(err)
		}
		client.realtimeWaitGroup.Wait()
		cancel()
		if !called || client.IsRealtimeConnected() {
			t.Fatal("expected a ready event followed by a clean disconnect")
		}
	}
}

func TestRealtimeHandshakeDeadline(t *testing.T) {
	for _, mode := range []string{"no headers", "headers without handshake", "incomplete line"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var attempts atomic.Int32
				var timedOut atomic.Bool
				var ready []bool
				client := postTestClient(func(r *http.Request) (*http.Response, error) {
					if r.URL.Query().Get("action") == "sendHeartbeat" {
						return voyagerReply(""), nil
					}
					if attempts.Add(1) > 1 {
						return openRealtimeStream(r, readyLine), nil
					}
					switch mode {
					case "no headers":
						<-r.Context().Done()
						return nil, r.Context().Err()
					case "incomplete line":
						return openRealtimeStream(r, "data: {"), nil
					default:
						time.Sleep(22 * time.Second)
						return openRealtimeStream(r, ": keep-alive\n\n"), nil
					}
				})
				client.handlers.TransientDisconnect = func(_ context.Context, err error) { timedOut.Store(errors.Is(err, context.DeadlineExceeded)) }
				client.handlers.ClientConnection = func(_ context.Context, conn *ClientConnection) {
					ready = append(ready, conn.Reconnected)
				}
				if err := client.RealtimeConnect(t.Context()); err != nil {
					t.Fatal(err)
				}
				defer client.RealtimeDisconnect()
				time.Sleep(29 * time.Second)
				synctest.Wait()
				if client.IsRealtimeConnected() || attempts.Load() != 1 || timedOut.Load() {
					t.Fatal("premature handshake or timeout")
				}
				time.Sleep(1500 * time.Millisecond)
				synctest.Wait()
				if !timedOut.Load() || attempts.Load() != 1 {
					t.Fatalf("handshake timeout missing: attempts=%d", attempts.Load())
				}
				time.Sleep(3 * time.Second)
				synctest.Wait()
				if !client.IsRealtimeConnected() || attempts.Load() != 2 || !slices.Equal(ready, []bool{false}) {
					t.Fatalf("first successful handshake: attempts=%d recovery flags=%v", attempts.Load(), ready)
				}
			})
		})
	}
}

func TestRealtimeHeartbeatRecovery(t *testing.T) {
	const timeout, broken = 0, -1
	for _, tc := range []struct {
		name       string
		results    []int
		disconnect time.Duration
	}{
		{"two timeouts", []int{timeout, timeout}, 90 * time.Second},
		{"two service errors", []int{503, 502}, time.Minute},
		{"mixed failures", []int{timeout, 503}, 75 * time.Second},
		{"success resets streak", []int{503, 204, 503, 204, timeout, 503}, 315 * time.Second},
		{"broken connection", []int{204, broken}, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var streams, sent, disconnects atomic.Int32
				var flags []bool
				client := postTestClient(func(r *http.Request) (*http.Response, error) {
					if r.URL.Query().Get("action") != "sendHeartbeat" {
						streams.Add(1)
						return openRealtimeStream(r, readyLine+readyLine), nil
					}
					if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) != 15*time.Second {
						t.Errorf("unexpected heartbeat deadline %v", deadline)
					}
					n := int(sent.Add(1))
					if n > len(tc.results) {
						return voyagerReply(""), nil
					}
					switch code := tc.results[n-1]; code {
					case timeout:
						<-r.Context().Done()
						return nil, r.Context().Err()
					case broken:
						return nil, io.ErrUnexpectedEOF
					default:
						resp := voyagerReply("")
						resp.StatusCode = code
						return resp, nil
					}
				})
				client.handlers.ClientConnection = func(_ context.Context, conn *ClientConnection) {
					flags = append(flags, conn.Reconnected)
				}
				client.handlers.TransientDisconnect = func(context.Context, error) { disconnects.Add(1) }
				if err := client.RealtimeConnect(t.Context()); err != nil {
					t.Fatal(err)
				}
				defer client.RealtimeDisconnect()
				time.Sleep(tc.disconnect - time.Millisecond)
				synctest.Wait()
				if !client.IsRealtimeConnected() || streams.Load() != 1 || disconnects.Load() != 0 {
					t.Fatal("reconnected too early")
				}
				time.Sleep(2 * time.Millisecond)
				synctest.Wait()
				if client.IsRealtimeConnected() || !client.IsLoggedIn() || int(sent.Load()) != len(tc.results) || disconnects.Load() != 1 {
					t.Fatalf("expected transient disconnect, heartbeats=%d disconnects=%d", sent.Load(), disconnects.Load())
				}
				time.Sleep(3 * time.Second)
				synctest.Wait()
				if !client.IsRealtimeConnected() || streams.Load() != 2 || int(sent.Load()) != len(tc.results)+1 ||
					!slices.Equal(flags, []bool{false, false, true, false}) {
					t.Fatalf("streams=%d heartbeats=%d recovery flags=%v", streams.Load(), sent.Load(), flags)
				}
			})
		})
	}
}

func TestRealtimeHealthyIdleAndExplicitStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var streams, sent, disconnects int
		client := postTestClient(func(r *http.Request) (*http.Response, error) {
			if r.URL.Query().Get("action") != "sendHeartbeat" {
				streams++
				return openRealtimeStream(r, readyLine), nil
			}
			sent++
			if sent == 11 {
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			return voyagerReply(""), nil
		})
		client.handlers.TransientDisconnect = func(context.Context, error) { disconnects++ }
		if err := client.RealtimeConnect(t.Context()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10*time.Minute + time.Second)
		synctest.Wait()
		if !client.IsRealtimeConnected() || streams != 1 || sent != 11 {
			t.Fatalf("healthy idle stream: connections=%d heartbeats=%d", streams, sent)
		}
		start := time.Now()
		client.RealtimeDisconnect()
		if time.Since(start) != 0 || client.IsRealtimeConnected() || disconnects != 0 {
			t.Fatal("explicit stop waited on a heartbeat or triggered recovery")
		}
	})
}

func TestRealtimeHeartbeatAuthenticationRejection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var streams, rejections int
		client := postTestClient(func(r *http.Request) (*http.Response, error) {
			if r.URL.Query().Get("action") != "sendHeartbeat" {
				streams++
				return openRealtimeStream(r, readyLine), nil
			}
			resp := voyagerReply("")
			resp.StatusCode = http.StatusUnauthorized
			return resp, nil
		})
		client.handlers.BadCredentials = func(context.Context, error) { rejections++ }
		if err := client.RealtimeConnect(t.Context()); err != nil {
			t.Fatal(err)
		}
		defer client.RealtimeDisconnect()
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if streams != 2 || rejections != 1 || client.IsLoggedIn() || client.IsRealtimeConnected() {
			t.Fatalf("streams=%d rejections=%d", streams, rejections)
		}
	})
}

func TestRealtimeBackoffSurvivesUnhealthyStreams(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var opened []time.Time
		client := postTestClient(func(r *http.Request) (*http.Response, error) {
			if r.URL.Query().Get("action") == "sendHeartbeat" {
				resp := voyagerReply("")
				resp.StatusCode = http.StatusServiceUnavailable
				return resp, nil
			}
			opened = append(opened, time.Now())
			return openRealtimeStream(r, readyLine), nil
		})
		if err := client.RealtimeConnect(t.Context()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(4 * time.Minute)
		client.RealtimeDisconnect()
		if len(opened) != 4 {
			t.Fatalf("stream attempts=%d", len(opened))
		}
		for i := 1; i < len(opened); i++ {
			// Each broken stream lives for one minute, then uses jittered backoff.
			minWait := time.Second << (i - 1)
			delay := opened[i].Sub(opened[i-1]) - time.Minute
			if delay < minWait || delay >= 2*minWait {
				t.Fatalf("reconnect %d: delay=%s", i, delay)
			}
		}
	})
}

func TestRealtimeReadErrorPreservesCause(t *testing.T) {
	client := postTestClient(func(r *http.Request) (*http.Response, error) {
		resp := voyagerReply("")
		if r.URL.Query().Get("action") != "sendHeartbeat" {
			resp.Body = io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))
		}
		return resp, nil
	})
	_, err := client.readRealtimeStream(t.Context(), true)
	if !errors.Is(err, errRealtimeStreamRead) || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("missing stream error or cause: %v", err)
	}
}

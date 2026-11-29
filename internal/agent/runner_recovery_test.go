// See LICENSE file in the project root for license information.

package agent

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rstreamlabs/rstream-go"
	"github.com/rstreamlabs/rstream-operator/internal/agentconfig"
)

type attemptsReporter struct {
	NoopReporter
	failure  error
	attempts int
	reports  int
	cancel   context.CancelFunc
}

func (r *attemptsReporter) Connecting(context.Context) (string, error) {
	r.attempts++
	if r.attempts == 2 && r.cancel != nil {
		r.cancel()
	}
	return "", r.failure
}
func (r *attemptsReporter) Disconnected(context.Context, error) error { r.reports++; return nil }

func recoveryConfig() agentconfig.Config {
	return agentconfig.Config{Connection: agentconfig.ConnectionConfig{Engine: "engine.test:443"}, Tunnel: agentconfig.TunnelConfig{Name: "web"}, Target: agentconfig.TargetConfig{Host: "localhost", Port: "8080"}}
}
func TestRunnerHonorsOwnerCancellationAndPermanentEngineRejections(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		attempts int
	}{
		{"attempt cancellation", context.Canceled, 2},
		{"joined transport timeout", errors.Join(errors.New("QUIC unavailable"), context.DeadlineExceeded), 2},
		{"permanent rejection", errors.Join(context.DeadlineExceeded, &rstream.EngineError{Code: rstream.EngineErrorCodeUnauthorized}), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				reporter := &attemptsReporter{failure: tc.err}
				if tc.attempts == 2 {
					reporter.cancel = cancel
				}
				done := make(chan error, 1)
				go func() { done <- (&Runner{Config: recoveryConfig(), Reporter: reporter}).Run(ctx) }()
				time.Sleep(time.Minute)
				synctest.Wait()
				if reporter.attempts != tc.attempts || reporter.reports != 1 {
					t.Errorf("attempts=%d reports=%d", reporter.attempts, reporter.reports)
				}
				cancel()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestAgentRelayCancellationJoinsActiveIO(t *testing.T) {
	for _, network := range []string{"tcp", "udp"} {
		t.Run(network, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var sessions sync.WaitGroup
			var target agentconfig.TargetConfig
			var backend io.Reader
			var remote net.Conn
			deadline := time.Now().Add(4 * time.Second)
			if network == "tcp" {
				listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Close()
				if err := listener.SetDeadline(deadline); err != nil {
					t.Fatal(err)
				}
				target.Host, target.Port, err = net.SplitHostPort(listener.Addr().String())
				if err != nil {
					t.Fatal(err)
				}
				client, inbound := net.Pipe()
				defer client.Close()
				remote = client
				sessions.Go(func() { proxyTCP(ctx, inbound, target, slog.Default()) })
				server, err := listener.AcceptTCP()
				if err != nil {
					t.Fatal(err)
				}
				defer server.Close()
				_ = server.SetDeadline(deadline)
				backend = server
			} else {
				server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
				if err != nil {
					t.Fatal(err)
				}
				defer server.Close()
				_ = server.SetDeadline(deadline)
				backend = server
				target.Host, target.Port, err = net.SplitHostPort(server.LocalAddr().String())
				if err != nil {
					t.Fatal(err)
				}
				inbound, err := net.ListenPacket("udp4", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer inbound.Close()
				remote, err = net.Dial("udp4", inbound.LocalAddr().String())
				if err != nil {
					t.Fatal(err)
				}
				defer remote.Close()
				sessions.Go(func() { proxyUDP(ctx, inbound, remote.LocalAddr(), target, slog.Default()) })
			}
			_ = remote.SetDeadline(deadline)
			if _, err := remote.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
			var data [1]byte
			if _, err := io.ReadFull(backend, data[:]); err != nil || data[0] != 'x' {
				t.Fatalf("relay delivered %q, error %v", data, err)
			}
			cancel()
			joined := make(chan struct{})
			go func() { sessions.Wait(); close(joined) }()
			select {
			case <-joined:
			case <-time.After(time.Second):
				t.Fatal("active relay did not release both sockets after cancellation")
			}
			if network == "tcp" {
				if _, err := backend.Read(data[:]); !errors.Is(err, io.EOF) {
					t.Fatalf("backend remained open after shutdown: %v", err)
				}
			}
		})
	}
}

func TestProxyTCPPreservesResponseAfterClientHalfClose(t *testing.T) {
	deadline := time.Now().Add(5 * time.Second)
	listen := func() *net.TCPListener {
		t.Helper()
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		if err := l.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		return l
	}
	accept := func(l *net.TCPListener) *net.TCPConn {
		t.Helper()
		c, err := l.AcceptTCP()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		if err := c.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		return c
	}
	front, back := listen(), listen()
	client, err := net.DialTCP("tcp4", nil, front.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	inbound := accept(front)
	host, port, err := net.SplitHostPort(back.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		proxyTCP(ctx, inbound, agentconfig.TargetConfig{Host: host, Port: port}, slog.Default())
	}()
	defer func() { cancel(); <-done }()
	backend := accept(back)
	if _, err := io.WriteString(client, "request"); err != nil {
		t.Fatal(err)
	}
	if err := client.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if data, err := io.ReadAll(backend); err != nil || string(data) != "request" {
		t.Fatalf("backend received %q, error %v", data, err)
	}
	if _, err := io.WriteString(backend, "response after EOF"); err != nil {
		t.Fatal(err)
	}
	if err := backend.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if data, err := io.ReadAll(client); err != nil || string(data) != "response after EOF" {
		t.Fatalf("client received %q, error %v", data, err)
	}
	<-done
}

type blockedDisconnectReporter struct {
	NoopReporter
	opens    int
	writes   int
	outcomes chan error
}

func (r *blockedDisconnectReporter) Connecting(context.Context) (string, error) {
	r.opens++
	return "", &rstream.EngineError{Code: rstream.EngineErrorCodeUnauthorized}
}
func (r *blockedDisconnectReporter) Disconnected(ctx context.Context, _ error) error {
	r.writes++
	if r.writes == 1 {
		<-ctx.Done()
		r.outcomes <- ctx.Err()
		return ctx.Err()
	}
	r.outcomes <- nil
	return nil
}

func TestPermanentRejectionSurvivesBlockedStatusWrite(t *testing.T) {
	for _, stop := range []bool{false, true} {
		name := "report deadline"
		if stop {
			name = "owner cancellation"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				reporter := &blockedDisconnectReporter{outcomes: make(chan error, 2)}
				done := make(chan error, 1)
				go func() { done <- (&Runner{Config: recoveryConfig(), Reporter: reporter}).Run(ctx) }()
				synctest.Wait()
				if stop {
					cancel()
					if err := <-reporter.outcomes; !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
				} else {
					if err := <-reporter.outcomes; !errors.Is(err, context.DeadlineExceeded) {
						t.Fatal(err)
					}
					if err := <-reporter.outcomes; err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Minute)
					cancel()
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				want := 2
				if stop {
					want = 1
				}
				if reporter.opens != 1 || reporter.writes != want {
					t.Fatalf("permanent refusal: opens=%d status writes=%d", reporter.opens, reporter.writes)
				}
			})
		})
	}
}

// See LICENSE file in the project root for license information.
package agent

import (
	"context"
	"errors"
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

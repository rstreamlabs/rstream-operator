// See LICENSE file in the project root for license information.

package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/rstreamlabs/rstream-go"
	"github.com/rstreamlabs/rstream-operator/internal/agentconfig"
)

type Runner struct {
	Config   agentconfig.Config
	Reporter Reporter
	Health   *HealthState
	Logger   *slog.Logger
}

func (r *Runner) Run(ctx context.Context) error {
	if err := ValidateConfig(r.Config); err != nil {
		return err
	}
	reporter := r.Reporter
	if reporter == nil {
		reporter = NoopReporter{}
	}
	health := r.Health
	if health == nil {
		health = &HealthState{}
	}
	logger := r.Logger
	if logger == nil {
		logger = slog.Default()
	}
	initial, maximum, err := RetryDurations(r.Config)
	if err != nil {
		return err
	}
	backoff := newBackoff(initial, maximum)
	sessionCtx, stopSessions := context.WithCancel(ctx)
	var sessions sync.WaitGroup
	defer func() { stopSessions(); sessions.Wait() }()
	for {
		if err := ctx.Err(); err != nil {
			health.SetReady(false)
			return nil
		}
		health.SetReady(false)
		err := r.runOnce(sessionCtx, reporter, health, logger, &sessions, backoff.Reset)
		health.SetReady(false)
		if errors.Is(err, errSuperseded) {
			stopSessions()
			<-ctx.Done()
			return nil
		}
		if ctx.Err() != nil || err == nil {
			return nil
		}
		permanent := terminalEngineRejection(err)
		for {
			reportCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			reportErr := reporter.Disconnected(reportCtx, err)
			cancel()
			if errors.Is(reportErr, errSuperseded) {
				stopSessions()
				<-ctx.Done()
				return nil
			}
			if ctx.Err() != nil {
				return nil
			}
			if reportErr == nil {
				break
			}
			logger.Warn("Failed to record tunnel disconnection", "error", reportErr)
			if !permanent {
				break
			}
			select {
			case <-time.After(backoff.Next()):
			case <-ctx.Done():
				return nil
			}
		}
		if permanent {
			logger.Error("Engine rejected tunnel; waiting for configuration or credentials to change", "error", err)
			<-ctx.Done()
			return nil
		}
		retryIn := backoff.Next()
		logger.Warn("Tunnel disconnected; retrying", "error", err, "retry_in", retryIn.String())
		select {
		case <-time.After(retryIn):
		case <-ctx.Done():
			return nil
		}
	}
}

func terminalEngineRejection(err error) bool {
	var engineErr *rstream.EngineError
	if !errors.As(err, &engineErr) || engineErr.Retryable() {
		return false
	}
	// Older Engines reported an occupied stable address as an invalid request.
	if engineErr.Code == rstream.EngineErrorCodeInvalidRequest {
		switch strings.TrimSpace(engineErr.Message) {
		case "Hostname is already in use.", "TCP port is already in use.", "Registered WebTTY server is already online.":
			return false
		}
	}
	return true
}

func (r *Runner) runOnce(ctx context.Context, reporter Reporter, health *HealthState, logger *slog.Logger, sessions *sync.WaitGroup, onOnline func()) error {
	statusCtx, cancelStatus := context.WithTimeout(ctx, 10*time.Second)
	confirmed, err := reporter.Connecting(statusCtx)
	cancelStatus()
	if err != nil {
		return fmt.Errorf("read tunnel status: %w", err)
	}
	props, err := TunnelProperties(r.Config.Tunnel, confirmed)
	if err != nil {
		return err
	}
	client, err := NewRstreamClient(r.Config)
	if err != nil {
		return err
	}
	defer func() {
		if err := client.Close(); err != nil {
			logger.Warn("Failed to close tunnel client", "error", err)
		}
	}()
	setupCtx, cancelSetup := context.WithTimeout(ctx, 30*time.Second)
	defer cancelSetup()
	ctrl, err := client.Connect(setupCtx, nil)
	if err != nil {
		return fmt.Errorf("connect control channel: %w", err)
	}
	defer ctrl.Close()
	cancelSetup()
	openCtx, cancelOpen := context.WithTimeout(ctx, 30*time.Second)
	defer cancelOpen()
	tunnel, err := openTunnel(openCtx, ctrl, props, r.Config.Connection)
	if err != nil {
		return fmt.Errorf("create tunnel: %w", err)
	}
	defer tunnel.Close()
	cancelOpen()
	resolvedProps, err := tunnel.Properties()
	if err != nil {
		return fmt.Errorf("read tunnel properties: %w", err)
	}
	forwardingAddress, err := tunnel.ForwardingAddress()
	if err != nil {
		return fmt.Errorf("read forwarding address: %w", err)
	}
	online := OnlineStatus{
		TunnelID:          stringPtrValue(resolvedProps.ID),
		Hostname:          firstNonEmpty(stringPtrValue(resolvedProps.Hostname), stringPtrValue(resolvedProps.Host)),
		ForwardingAddress: forwardingAddress,
		RstreamName:       stringPtrValue(resolvedProps.Name),
		Target:            targetAddress(r.Config.Target),
	}
	statusCtx, cancelStatus = context.WithTimeout(ctx, 10*time.Second)
	err = reporter.Online(statusCtx, online)
	cancelStatus()
	if err != nil {
		return fmt.Errorf("record online tunnel: %w", err)
	}
	health.SetReady(true)
	defer health.SetReady(false)
	onOnline()
	logger.Info("Tunnel online",
		"tunnel_id", online.TunnelID,
		"forwarding_address", online.ForwardingAddress,
		"target", online.Target,
	)
	if l, ok := tunnel.(net.Listener); ok {
		return serveWithContext(ctx, l.Close, func() error {
			return serveTCP(ctx, l, r.Config.Target, logger, sessions)
		})
	}
	if pl, ok := tunnel.(rstream.PacketListener); ok {
		return serveWithContext(ctx, pl.Close, func() error {
			return serveUDP(ctx, pl, r.Config.Target, logger, sessions)
		})
	}
	return fmt.Errorf("tunnel does not implement net.Listener or rstream.PacketListener")
}

func serveWithContext(ctx context.Context, closeFn func() error, fn func() error) error {
	errCh := make(chan error, 1)
	go func() { errCh <- fn() }()
	select {
	case <-ctx.Done():
		_ = closeFn()
		<-errCh
		return context.Canceled
	case err := <-errCh:
		return err
	}
}

func serveTCP(ctx context.Context, listener net.Listener, target agentconfig.TargetConfig, logger *slog.Logger, sessions *sync.WaitGroup) error {
	for {
		inbound, err := listener.Accept()
		if err != nil {
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(50 * time.Millisecond):
					continue
				}
			}
			return err
		}
		sessions.Go(func() { proxyTCP(ctx, inbound, target, logger) })
	}
}

func proxyTCP(ctx context.Context, inbound net.Conn, target agentconfig.TargetConfig, logger *slog.Logger) {
	defer inbound.Close()
	dialer := net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	outbound, err := dialer.DialContext(ctx, "tcp", targetAddress(target))
	if err != nil {
		logger.Debug("Failed to dial target", "error", err, "target", targetAddress(target))
		return
	}
	defer outbound.Close()
	stop := context.AfterFunc(ctx, func() { _ = inbound.Close(); _ = outbound.Close() })
	defer stop()
	done := make(chan error, 2)
	go func() { done <- copyAndCloseWrite(outbound, inbound) }()
	go func() { done <- copyAndCloseWrite(inbound, outbound) }()
	if err := <-done; err != nil {
		_ = inbound.Close()
		_ = outbound.Close()
	}
	<-done
}

func copyAndCloseWrite(dst, src net.Conn) error {
	if _, err := io.Copy(dst, src); err != nil {
		return err
	}
	if conn, ok := dst.(interface{ CloseWrite() error }); ok {
		return conn.CloseWrite()
	}
	return dst.Close()
}

func serveUDP(ctx context.Context, listener rstream.PacketListener, target agentconfig.TargetConfig, logger *slog.Logger, sessions *sync.WaitGroup) error {
	for {
		inbound, remote, err := listener.Accept()
		if err != nil {
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(50 * time.Millisecond):
					continue
				}
			}
			return err
		}
		sessions.Go(func() { proxyUDP(ctx, inbound, remote, target, logger) })
	}
}

func proxyUDP(ctx context.Context, inbound net.PacketConn, remote net.Addr, target agentconfig.TargetConfig, logger *slog.Logger) {
	defer inbound.Close()
	outbound, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "udp", targetAddress(target))
	if err != nil {
		logger.Debug("Failed to dial UDP target", "error", err, "target", targetAddress(target))
		return
	}
	defer outbound.Close()
	stop := context.AfterFunc(ctx, func() { _ = inbound.Close(); _ = outbound.Close() })
	defer stop()
	done := make(chan struct{}, 2)
	go func() {
		buf := make([]byte, 65535)
		for {
			n, _, err := inbound.ReadFrom(buf)
			if err != nil {
				break
			}
			if _, err := outbound.Write(buf[:n]); err != nil {
				break
			}
		}
		done <- struct{}{}
	}()
	go func() {
		buf := make([]byte, 65535)
		for {
			n, err := outbound.Read(buf)
			if err != nil {
				break
			}
			if _, err := inbound.WriteTo(buf[:n], remote); err != nil {
				break
			}
		}
		done <- struct{}{}
	}()
	<-done
	_ = inbound.Close()
	_ = outbound.Close()
	<-done
}

func targetAddress(target agentconfig.TargetConfig) string {
	return net.JoinHostPort(strings.TrimSpace(target.Host), strings.TrimSpace(target.Port))
}

func stringPtrValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

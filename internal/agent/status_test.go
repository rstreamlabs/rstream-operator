// See LICENSE file in the project root for license information.

package agent

import (
	"context"
	"errors"
	"testing"

	tunnelsv1alpha1 "github.com/rstreamlabs/rstream-operator/api/v1alpha1"
	"github.com/rstreamlabs/rstream-operator/internal/agentconfig"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestConnectingReusesOnlyTheConfirmedPublicHostname(t *testing.T) {
	const assigned = "stream.t.public.example"
	for _, test := range []struct {
		name   string
		status tunnelsv1alpha1.RstreamTunnelStatus
		want   string
	}{
		{name: "first connection"},
		{name: "legacy guess", status: tunnelsv1alpha1.RstreamTunnelStatus{Hostname: "stream.t.regional.example"}},
		{name: "legacy guess differs from last address", status: tunnelsv1alpha1.RstreamTunnelStatus{TunnelID: "old", Hostname: "stream.t.regional.example", ForwardingAddress: "https://" + assigned}},
		{name: "previous HTTP agent", status: tunnelsv1alpha1.RstreamTunnelStatus{TunnelID: "old", Hostname: assigned, ForwardingAddress: "https://" + assigned}, want: assigned},
		{name: "previous TLS agent", status: tunnelsv1alpha1.RstreamTunnelStatus{TunnelID: "old", Hostname: assigned, ForwardingAddress: assigned + " (tls)"}, want: assigned},
	} {
		t.Run(test.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			if err := tunnelsv1alpha1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			tunnel := &tunnelsv1alpha1.RstreamTunnel{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "demo"}, Status: test.status}
			c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(tunnel).WithObjects(tunnel).Build()
			reporter := NewKubernetesReporter(c, agentconfig.KubernetesConfig{Enabled: true, Namespace: "demo", TunnelName: "web"})
			got, err := reporter.Connecting(context.Background())
			if err != nil || got != test.want {
				t.Fatalf("Connecting() = %q, %v; want %q", got, err, test.want)
			}
		})
	}
}

func TestReporterRejectsSupersededIdentityAndGeneration(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := tunnelsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, uid, generation string
		deleting, stale       bool
	}{
		{"current", "uid", "2", false, false},
		{"earlier rollout", "uid", "1", false, true},
		{"recreated", "old", "2", false, true},
		{"finalizing", "uid", "2", true, true},
		{"older manifest", "", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RSTREAM_TUNNEL_UID", tc.uid)
			t.Setenv("RSTREAM_TUNNEL_GENERATION", tc.generation)
			tunnel := &tunnelsv1alpha1.RstreamTunnel{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "test", UID: "uid", Generation: 2}}
			if tc.deleting {
				now := metav1.Now()
				tunnel.DeletionTimestamp = &now
				tunnel.Finalizers = []string{"test"}
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(tunnel).WithObjects(tunnel).Build()
			reporter := NewKubernetesReporter(c, agentconfig.KubernetesConfig{Enabled: true, Namespace: "test", TunnelName: "web"})
			for _, write := range []func() error{
				func() error { _, err := reporter.Connecting(t.Context()); return err },
				func() error { return reporter.Online(t.Context(), OnlineStatus{TunnelID: "new"}) },
				func() error { return reporter.Disconnected(t.Context(), errors.New("disconnected")) },
			} {
				if err := write(); errors.Is(err, errSuperseded) != tc.stale || (!tc.stale && err != nil) {
					t.Fatalf("status patch returned %v", err)
				}
			}
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(tunnel), tunnel); err != nil {
				t.Fatal(err)
			}
			if tc.stale && (len(tunnel.Status.Conditions) != 0 || tunnel.Status.TunnelID != "") {
				t.Fatalf("stale write committed: %+v", tunnel.Status)
			}
		})
	}
}

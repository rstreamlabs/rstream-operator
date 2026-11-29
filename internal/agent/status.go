// See LICENSE file in the project root for license information.

package agent

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	tunnelsv1alpha1 "github.com/rstreamlabs/rstream-operator/api/v1alpha1"
	"github.com/rstreamlabs/rstream-operator/internal/agentconfig"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type Reporter interface {
	Connecting(context.Context) (string, error)
	Online(context.Context, OnlineStatus) error
	Disconnected(context.Context, error) error
}

type OnlineStatus struct {
	TunnelID          string
	Hostname          string
	ForwardingAddress string
	RstreamName       string
	Target            string
}

type NoopReporter struct{}

func (NoopReporter) Connecting(context.Context) (string, error) { return "", nil }
func (NoopReporter) Online(context.Context, OnlineStatus) error { return nil }
func (NoopReporter) Disconnected(context.Context, error) error  { return nil }

var errSuperseded = errors.New("tunnel configuration superseded")

type KubernetesReporter struct {
	uid        string
	generation string
	client     client.Client
	key        types.NamespacedName
	pod        string
}

func NewKubernetesReporter(c client.Client, cfg agentconfig.KubernetesConfig) Reporter {
	if !cfg.Enabled || c == nil {
		return NoopReporter{}
	}
	pod := ""
	if cfg.PodNameEnv != "" {
		pod = os.Getenv(cfg.PodNameEnv)
	}
	namespace := strings.TrimSpace(cfg.Namespace)
	if cfg.PodNamespaceEnv != "" {
		if envNamespace := strings.TrimSpace(os.Getenv(cfg.PodNamespaceEnv)); envNamespace != "" {
			namespace = envNamespace
		}
	}
	return &KubernetesReporter{
		client:     c,
		uid:        os.Getenv("RSTREAM_TUNNEL_UID"),
		generation: os.Getenv("RSTREAM_TUNNEL_GENERATION"),
		key: types.NamespacedName{
			Namespace: namespace,
			Name:      cfg.TunnelName,
		},
		pod: pod,
	}
}

func (r *KubernetesReporter) Connecting(ctx context.Context) (string, error) {
	var hostname string
	err := r.patch(ctx, func(t *tunnelsv1alpha1.RstreamTunnel) {
		hostname = confirmedHostname(t.Status)
		t.Status.LastError = ""
		setCondition(&t.Status.Conditions, metav1.Condition{
			Type:               tunnelsv1alpha1.ConditionTunnelReady,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: t.Generation,
			Reason:             tunnelsv1alpha1.ReasonTunnelConnecting,
			Message:            "Tunnel agent is connecting to rstream.",
		})
		setCondition(&t.Status.Conditions, metav1.Condition{
			Type:               tunnelsv1alpha1.ConditionReady,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: t.Generation,
			Reason:             tunnelsv1alpha1.ReasonWaitingForTunnel,
			Message:            "Waiting for the rstream tunnel to become ready.",
		})
	})
	return hostname, err
}

func confirmedHostname(status tunnelsv1alpha1.RstreamTunnelStatus) string {
	// Earlier controllers wrote a guessed hostname before the first connection.
	// Only reuse a name the Engine returned for an online tunnel.
	endpoint, _, _ := strings.Cut(status.ForwardingAddress, " ")
	if !strings.Contains(endpoint, "://") {
		endpoint = "//" + endpoint
	}
	address, err := url.Parse(endpoint)
	if err != nil || status.TunnelID == "" || !strings.EqualFold(address.Hostname(), status.Hostname) {
		return ""
	}
	return status.Hostname
}

func (r *KubernetesReporter) Online(ctx context.Context, status OnlineStatus) error {
	return r.patch(ctx, func(t *tunnelsv1alpha1.RstreamTunnel) {
		t.Status.TunnelID = status.TunnelID
		t.Status.Hostname = status.Hostname
		t.Status.ForwardingAddress = status.ForwardingAddress
		t.Status.RstreamName = status.RstreamName
		t.Status.Target = status.Target
		t.Status.LastError = ""
		message := "Tunnel is online."
		if r.pod != "" {
			message = "Tunnel is online from agent pod " + r.pod + "."
		}
		setCondition(&t.Status.Conditions, metav1.Condition{
			Type:               tunnelsv1alpha1.ConditionTunnelReady,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: t.Generation,
			Reason:             tunnelsv1alpha1.ReasonTunnelOnline,
			Message:            message,
		})
		setCondition(&t.Status.Conditions, metav1.Condition{
			Type:               tunnelsv1alpha1.ConditionReady,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: t.Generation,
			Reason:             tunnelsv1alpha1.ReasonReady,
			Message:            "Tunnel is ready.",
		})
	})
}

func (r *KubernetesReporter) Disconnected(ctx context.Context, err error) error {
	message := "Tunnel is disconnected."
	if err != nil {
		message = err.Error()
	}
	reason := tunnelsv1alpha1.ReasonTunnelDisconnected
	readyReason := tunnelsv1alpha1.ReasonWaitingForTunnel
	readyMessage := "Waiting for the rstream tunnel to reconnect."
	if terminalEngineRejection(err) {
		reason = tunnelsv1alpha1.ReasonTunnelRejected
		readyReason = reason
		readyMessage = "Engine rejected this tunnel. Update its configuration or credentials."
	}
	return r.patch(ctx, func(t *tunnelsv1alpha1.RstreamTunnel) {
		t.Status.LastError = message
		setCondition(&t.Status.Conditions, metav1.Condition{
			Type:               tunnelsv1alpha1.ConditionTunnelReady,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: t.Generation,
			Reason:             reason,
			Message:            message,
		})
		setCondition(&t.Status.Conditions, metav1.Condition{
			Type:               tunnelsv1alpha1.ConditionReady,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: t.Generation,
			Reason:             readyReason,
			Message:            readyMessage,
		})
	})
}

func (r *KubernetesReporter) patch(ctx context.Context, mutate func(*tunnelsv1alpha1.RstreamTunnel)) error {
	if r == nil || r.client == nil {
		return nil
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var tunnel tunnelsv1alpha1.RstreamTunnel
		if err := r.client.Get(ctx, r.key, &tunnel); err != nil {
			return err
		}
		if !tunnel.DeletionTimestamp.IsZero() || (r.uid != "" && string(tunnel.UID) != r.uid) || (r.generation != "" && strconv.FormatInt(tunnel.Generation, 10) != r.generation) {
			return errSuperseded
		}
		before := tunnel.DeepCopy()
		tunnel.Status.ObservedGeneration = tunnel.Generation
		mutate(&tunnel)
		for i := range tunnel.Status.Conditions {
			if tunnel.Status.Conditions[i].LastTransitionTime.IsZero() {
				tunnel.Status.Conditions[i].LastTransitionTime = metav1.NewTime(time.Now())
			}
		}
		return r.client.Status().Patch(ctx, &tunnel, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	})
}

func setCondition(conditions *[]metav1.Condition, condition metav1.Condition) {
	meta.SetStatusCondition(conditions, condition)
}

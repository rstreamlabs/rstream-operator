// See LICENSE file in the project root for license information.

package controller

import (
	"context"
	"errors"
	"fmt"

	tunnelsv1alpha1 "github.com/rstreamlabs/rstream-operator/api/v1alpha1"
	"github.com/rstreamlabs/rstream-operator/internal/resources"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func (r *RstreamTunnelReconciler) guestVersion(ctx context.Context, t *tunnelsv1alpha1.RstreamTunnel) (string, error) {
	g := t.Spec.GuestAccess()
	if g == nil {
		if _, required := t.Annotations[tunnelsv1alpha1.GuestRequiredAnnotation]; required {
			return "", errors.New("guest policy required, check the installed CRD")
		}
		return "", nil
	}
	if t.Spec.Protocol != "" && t.Spec.Protocol != tunnelsv1alpha1.ProtocolHTTP || t.Spec.Publish != nil && !*t.Spec.Publish || t.Spec.HTTP.Auth.Rstream != nil && *t.Spec.HTTP.Auth.Rstream || t.Spec.TLS != nil && (t.Spec.TLS.Mode == "passthrough" || t.Spec.TLS.MTLS != nil && *t.Spec.TLS.MTLS) {
		return "", errors.New("incompatible guest settings")
	}
	if g.PolicySecretRef == nil {
		return "", nil
	}
	ref := g.PolicySecretRef
	var secret corev1.Secret
	if err := r.Get(ctx, client.ObjectKey{Namespace: t.Namespace, Name: ref.Name}, &secret); err != nil {
		if apierrors.IsNotFound(err) {
			return "", errors.New("guest policy Secret is missing")
		}
		return "", fmt.Errorf("%w: %w", errDependencyRead, err)
	}
	if len(secret.Data[ref.Key]) == 0 {
		return "", errors.New("guest policy key is missing or empty")
	}
	return "guest:" + string(secret.UID) + ":" + secret.ResourceVersion, nil
}

func (r *RstreamTunnelReconciler) withdrawGuest(ctx context.Context, t *tunnelsv1alpha1.RstreamTunnel) error {
	var deployment appsv1.Deployment
	key := client.ObjectKey{Namespace: t.Namespace, Name: resources.NamesFor(t).Deployment}
	if err := r.Get(ctx, key, &deployment); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !metav1.IsControlledBy(&deployment, t) {
		return nil
	}
	return client.IgnoreNotFound(r.Delete(ctx, &deployment, client.PropagationPolicy(metav1.DeletePropagationForeground), client.Preconditions{UID: &deployment.UID}))
}

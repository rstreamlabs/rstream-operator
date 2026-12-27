// See LICENSE file in the project root for license information.

package controller

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	tunnelsv1alpha1 "github.com/rstreamlabs/rstream-operator/api/v1alpha1"
	"github.com/rstreamlabs/rstream-operator/internal/resources"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var errDependencyRead = errors.New("read Kubernetes dependency")

const tunnelFinalizer = "tunnels.rstream.io/finalizer"

// RstreamTunnelReconciler reconciles RstreamTunnel resources.
type RstreamTunnelReconciler struct {
	client.Client
	Scheme             *runtime.Scheme
	AgentImage         string
	ConnectionResolver connectionResolver
}

func (r *RstreamTunnelReconciler) connectionResolver() connectionResolver {
	if r.ConnectionResolver != nil {
		return r.ConnectionResolver
	}
	return defaultConnectionResolver{}
}

// +kubebuilder:rbac:groups=tunnels.rstream.io,resources=rstreamtunnels,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=tunnels.rstream.io,resources=rstreamtunnels/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=tunnels.rstream.io,resources=rstreamtunnels/finalizers,verbs=update
// +kubebuilder:rbac:groups=tunnels.rstream.io,resources=rstreamconnections,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=configmaps;serviceaccounts,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings,verbs=get;list;watch;create;update;patch;delete

func (r *RstreamTunnelReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := ctrl.LoggerFrom(ctx).WithValues("rstreamtunnel", req.NamespacedName.String())
	var tunnel tunnelsv1alpha1.RstreamTunnel
	if err := r.Get(ctx, req.NamespacedName, &tunnel); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !tunnel.ObjectMeta.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.finalize(ctx, &tunnel)
	}
	if !controllerutil.ContainsFinalizer(&tunnel, tunnelFinalizer) {
		controllerutil.AddFinalizer(&tunnel, tunnelFinalizer)
		if err := r.Update(ctx, &tunnel); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}
	guestVersion, err := r.guestVersion(ctx, &tunnel)
	if err != nil {
		if errors.Is(err, errDependencyRead) {
			return ctrl.Result{}, err
		}
		if err := r.withdrawGuest(ctx, &tunnel); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, r.markTunnelBlocked(ctx, &tunnel, tunnelsv1alpha1.ReasonInvalidSpec, err.Error())
	}
	if err := validateTunnelSpec(&tunnel); err != nil {
		return ctrl.Result{}, r.markTunnelBlocked(ctx, &tunnel, tunnelsv1alpha1.ReasonInvalidSpec, err.Error())
	}
	resolvedConnection, err := r.resolveConnection(ctx, &tunnel)
	if err != nil {
		if ctx.Err() != nil {
			return ctrl.Result{}, context.Cause(ctx)
		}
		if errors.Is(err, errDependencyRead) {
			return ctrl.Result{}, err
		}
		if errors.Is(err, errProjectLookupUnavailable) {
			return projectLookupResult(r.markTunnelBlocked(ctx, &tunnel, tunnelsv1alpha1.ReasonProjectLookupUnavailable, err.Error()))
		}
		return ctrl.Result{}, r.markTunnelBlocked(ctx, &tunnel, tunnelsv1alpha1.ReasonConnectionMissing, err.Error())
	}
	target, err := r.resolveTarget(ctx, &tunnel)
	if err != nil {
		if errors.Is(err, errDependencyRead) {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, r.markTargetBlocked(ctx, &tunnel, err)
	}
	agentConfig := resources.BuildAgentConfig(&tunnel, resolvedConnection.Connection, target, requestedHostname(&tunnel), resolvedConnection.Engine)
	agentConfig.Connection.StableDomainEngine = resolvedConnection.StableDomainEngine
	configYAML, err := resources.MarshalAgentConfig(agentConfig)
	if err != nil {
		return ctrl.Result{}, err
	}
	opts := resources.BuildOptions{
		AgentImage:             r.AgentImage,
		ConfigYAML:             configYAML,
		SecretResourceVersions: resolvedConnection.SecretResourceVersions,
		Scheme:                 r.Scheme,
	}
	if guestVersion != "" {
		opts.SecretResourceVersions = append(opts.SecretResourceVersions, guestVersion)
	}
	if err := r.applyChildren(ctx, &tunnel, resolvedConnection.Connection, opts); err != nil {
		return ctrl.Result{}, err
	}
	deploymentReady, err := r.deploymentReady(ctx, &tunnel)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.markReconciled(ctx, &tunnel, target, deploymentReady); err != nil {
		return ctrl.Result{}, err
	}
	logger.V(1).Info("Tunnel reconciled")
	return ctrl.Result{}, nil
}

type resolvedConnection struct {
	Connection             *tunnelsv1alpha1.RstreamConnection
	Engine                 string
	StableDomainEngine     string
	APIURL                 string
	ProjectID              string
	ProjectEndpoint        string
	SecretResourceVersions []string
}

func (r *RstreamTunnelReconciler) resolveConnection(ctx context.Context, tunnel *tunnelsv1alpha1.RstreamTunnel) (resolvedConnection, error) {
	var connection tunnelsv1alpha1.RstreamConnection
	key := types.NamespacedName{Namespace: tunnel.Namespace, Name: connectionName(tunnel)}
	if err := r.Get(ctx, key, &connection); err != nil {
		if apierrors.IsNotFound(err) {
			return resolvedConnection{}, fmt.Errorf("RstreamConnection %q was not found", key.Name)
		}
		return resolvedConnection{}, fmt.Errorf("%w: %w", errDependencyRead, err)
	}
	refs := secretRefs(&connection)
	if len(refs) == 0 {
		return resolvedConnection{}, fmt.Errorf("RstreamConnection %q must reference tokenSecretRef or mtls", key.Name)
	}
	agentSecretNames := make(map[string]struct{})
	for _, ref := range agentSecretRefs(&connection) {
		agentSecretNames[ref.Name] = struct{}{}
	}
	versionsByName := make(map[string]string, len(agentSecretNames))
	token := ""
	headers := make(map[string]string, len(connection.Spec.ControlPlaneHeaders))
	for _, ref := range refs {
		var secret corev1.Secret
		secretKey := types.NamespacedName{Namespace: connection.Namespace, Name: ref.Name}
		if err := r.Get(ctx, secretKey, &secret); err != nil {
			if apierrors.IsNotFound(err) {
				return resolvedConnection{}, fmt.Errorf("secret %q was not found", ref.Name)
			}
			return resolvedConnection{}, fmt.Errorf("%w: %w", errDependencyRead, err)
		}
		if err := validateSecretKey(&secret, ref); err != nil {
			return resolvedConnection{}, err
		}
		if connection.Spec.TokenSecretRef != nil && ref.Name == connection.Spec.TokenSecretRef.Name && ref.Key == connection.Spec.TokenSecretRef.Key {
			token = strings.TrimSpace(string(secret.Data[ref.Key]))
		}
		addControlPlaneHeaders(headers, &connection, ref, string(secret.Data[ref.Key]))
		if _, ok := agentSecretNames[ref.Name]; ok {
			versionsByName[ref.Name] = secret.ResourceVersion
		}
	}
	versions := make([]string, 0, len(versionsByName))
	for name, version := range versionsByName {
		versions = append(versions, name+":"+version)
	}
	sort.Strings(versions)
	resolution, err := r.connectionResolver().Resolve(ctx, &connection, token, headers)
	if err != nil {
		return resolvedConnection{}, err
	}
	return resolvedConnection{
		Connection:             &connection,
		Engine:                 resolution.Engine,
		StableDomainEngine:     resolution.StableDomainEngine,
		APIURL:                 resolution.APIURL,
		ProjectID:              resolution.ProjectID,
		ProjectEndpoint:        resolution.ProjectEndpoint,
		SecretResourceVersions: versions,
	}, nil
}

func (r *RstreamTunnelReconciler) resolveTarget(ctx context.Context, tunnel *tunnelsv1alpha1.RstreamTunnel) (resources.ResolvedTarget, error) {
	var svc corev1.Service
	key := types.NamespacedName{Namespace: serviceNamespace(tunnel), Name: tunnel.Spec.Target.Service.Name}
	if err := r.Get(ctx, key, &svc); err != nil {
		if apierrors.IsNotFound(err) {
			return resources.ResolvedTarget{}, fmt.Errorf("service %q was not found in namespace %q", key.Name, key.Namespace)
		}
		return resources.ResolvedTarget{}, fmt.Errorf("%w: %w", errDependencyRead, err)
	}
	return resolveServiceTarget(tunnel, &svc)
}

func requestedHostname(tunnel *tunnelsv1alpha1.RstreamTunnel) string {
	if tunnel.Spec.Protocol == tunnelsv1alpha1.ProtocolTCP || (tunnel.Spec.Publish != nil && !*tunnel.Spec.Publish) {
		return ""
	}
	return strings.TrimSpace(tunnel.Spec.Hostname)
}

func validateTunnelSpec(tunnel *tunnelsv1alpha1.RstreamTunnel) error {
	if tunnel.Spec.TCPPort != nil && tunnel.Spec.Protocol != tunnelsv1alpha1.ProtocolTCP {
		return fmt.Errorf("tcpPort requires protocol %q", tunnelsv1alpha1.ProtocolTCP)
	}
	if tunnel.Spec.Protocol != tunnelsv1alpha1.ProtocolTCP {
		return nil
	}
	if tunnel.Spec.Publish != nil && !*tunnel.Spec.Publish {
		return fmt.Errorf("protocol %q requires a published tunnel", tunnelsv1alpha1.ProtocolTCP)
	}
	if tunnel.Spec.Type != "" && tunnel.Spec.Type != tunnelsv1alpha1.TunnelTypeBytestream {
		return fmt.Errorf("protocol %q requires tunnel type %q", tunnelsv1alpha1.ProtocolTCP, tunnelsv1alpha1.TunnelTypeBytestream)
	}
	if strings.TrimSpace(tunnel.Spec.Hostname) != "" {
		return fmt.Errorf("protocol %q does not support hostname", tunnelsv1alpha1.ProtocolTCP)
	}
	if tunnel.Spec.HTTP != nil || tunnel.Spec.TLS != nil {
		return fmt.Errorf("protocol %q does not support HTTP or TLS settings", tunnelsv1alpha1.ProtocolTCP)
	}
	if tunnel.Spec.DatagramGuaranteedDelivery != nil && *tunnel.Spec.DatagramGuaranteedDelivery {
		return fmt.Errorf("protocol %q does not support datagram guaranteed delivery", tunnelsv1alpha1.ProtocolTCP)
	}
	return nil
}

func (r *RstreamTunnelReconciler) applyChildren(ctx context.Context, tunnel *tunnelsv1alpha1.RstreamTunnel, connection *tunnelsv1alpha1.RstreamConnection, opts resources.BuildOptions) error {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: resources.NamesFor(tunnel).ConfigMap, Namespace: tunnel.Namespace}}
	if _, err := createOrUpdate(ctx, r.Client, cm, func() error {
		return resources.ApplyConfigMap(cm, tunnel, opts)
	}); err != nil {
		return err
	}
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: resources.NamesFor(tunnel).ServiceAccount, Namespace: tunnel.Namespace}}
	if _, err := createOrUpdate(ctx, r.Client, sa, func() error {
		return resources.ApplyServiceAccount(sa, tunnel, opts)
	}); err != nil {
		return err
	}
	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: resources.NamesFor(tunnel).Role, Namespace: tunnel.Namespace}}
	if _, err := createOrUpdate(ctx, r.Client, role, func() error {
		return resources.ApplyRole(role, tunnel, opts)
	}); err != nil {
		return err
	}
	rb := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: resources.NamesFor(tunnel).RoleBinding, Namespace: tunnel.Namespace}}
	if _, err := createOrUpdate(ctx, r.Client, rb, func() error {
		return resources.ApplyRoleBinding(rb, tunnel, opts)
	}); err != nil {
		return err
	}
	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: resources.NamesFor(tunnel).Deployment, Namespace: tunnel.Namespace}}
	if _, err := createOrUpdate(ctx, r.Client, dep, func() error {
		return resources.ApplyDeployment(dep, tunnel, connection, opts)
	}); err != nil {
		return err
	}
	return nil
}

func createOrUpdate(ctx context.Context, c client.Client, obj client.Object, mutate controllerutil.MutateFn) (controllerutil.OperationResult, error) {
	var result controllerutil.OperationResult
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var err error
		result, err = controllerutil.CreateOrUpdate(ctx, c, obj, mutate)
		return err
	})
	return result, err
}

func (r *RstreamTunnelReconciler) deploymentReady(ctx context.Context, tunnel *tunnelsv1alpha1.RstreamTunnel) (bool, error) {
	var dep appsv1.Deployment
	key := types.NamespacedName{Namespace: tunnel.Namespace, Name: resources.NamesFor(tunnel).Deployment}
	if err := r.Get(ctx, key, &dep); err != nil {
		return false, err
	}
	return dep.Status.AvailableReplicas >= 1 && dep.Status.ReadyReplicas >= 1, nil
}

func (r *RstreamTunnelReconciler) markTunnelBlocked(ctx context.Context, observed *tunnelsv1alpha1.RstreamTunnel, reason, message string) error {
	return patchTunnelStatus(ctx, r.Client, observed, func(tunnel *tunnelsv1alpha1.RstreamTunnel) {
		tunnel.Status.LastError = message
		setCondition(&tunnel.Status.Conditions, tunnel.Generation, tunnelsv1alpha1.ConditionAccepted, metav1.ConditionFalse, reason, message)
		setReady(&tunnel.Status.Conditions, tunnel.Generation, metav1.ConditionFalse, reason, message)
	})
}

func (r *RstreamTunnelReconciler) markTargetBlocked(ctx context.Context, observed *tunnelsv1alpha1.RstreamTunnel, err error) error {
	message := err.Error()
	return patchTunnelStatus(ctx, r.Client, observed, func(tunnel *tunnelsv1alpha1.RstreamTunnel) {
		tunnel.Status.LastError = message
		setCondition(&tunnel.Status.Conditions, tunnel.Generation, tunnelsv1alpha1.ConditionAccepted, metav1.ConditionTrue, tunnelsv1alpha1.ReasonAccepted, "Tunnel spec is accepted.")
		setCondition(&tunnel.Status.Conditions, tunnel.Generation, tunnelsv1alpha1.ConditionResolved, metav1.ConditionFalse, tunnelsv1alpha1.ReasonServiceMissing, message)
		setReady(&tunnel.Status.Conditions, tunnel.Generation, metav1.ConditionFalse, tunnelsv1alpha1.ReasonServiceMissing, message)
	})
}

func (r *RstreamTunnelReconciler) markReconciled(ctx context.Context, tunnel *tunnelsv1alpha1.RstreamTunnel, target resources.ResolvedTarget, deploymentReady bool) error {
	names := resources.NamesFor(tunnel)
	return patchTunnelStatus(ctx, r.Client, tunnel, func(current *tunnelsv1alpha1.RstreamTunnel) {
		tunnelReady := meta.FindStatusCondition(current.Status.Conditions, tunnelsv1alpha1.ConditionTunnelReady)
		if tunnelReady != nil && tunnelReady.ObservedGeneration != current.Generation {
			tunnelReady = nil
		}
		if tunnelReady == nil || (tunnelReady.Reason != tunnelsv1alpha1.ReasonTunnelRejected && tunnelReady.Reason != tunnelsv1alpha1.ReasonTunnelDisconnected) {
			current.Status.LastError = ""
		}
		current.Status.AgentDeployment = names.Deployment
		current.Status.Target = target.Address()
		current.Status.RstreamName = resources.RstreamName(current)
		setCondition(&current.Status.Conditions, current.Generation, tunnelsv1alpha1.ConditionAccepted, metav1.ConditionTrue, tunnelsv1alpha1.ReasonAccepted, "Tunnel spec is accepted.")
		setCondition(&current.Status.Conditions, current.Generation, tunnelsv1alpha1.ConditionResolved, metav1.ConditionTrue, tunnelsv1alpha1.ReasonResolved, "Kubernetes target and rstream connection are resolved.")
		if deploymentReady {
			setCondition(&current.Status.Conditions, current.Generation, tunnelsv1alpha1.ConditionAgentReady, metav1.ConditionTrue, tunnelsv1alpha1.ReasonDeploymentAvailable, "Tunnel agent Deployment is available.")
		} else {
			setCondition(&current.Status.Conditions, current.Generation, tunnelsv1alpha1.ConditionAgentReady, metav1.ConditionFalse, tunnelsv1alpha1.ReasonDeploymentPending, "Tunnel agent Deployment is not available yet.")
			if conditionStatus(current.Status.Conditions, tunnelsv1alpha1.ConditionTunnelReady) == metav1.ConditionUnknown {
				setCondition(&current.Status.Conditions, current.Generation, tunnelsv1alpha1.ConditionTunnelReady, metav1.ConditionFalse, tunnelsv1alpha1.ReasonTunnelConnecting, "Tunnel agent has not reported readiness yet.")
			}
		}
		switch {
		case tunnelReady != nil && tunnelReady.Reason == tunnelsv1alpha1.ReasonTunnelRejected:
			setReady(&current.Status.Conditions, current.Generation, metav1.ConditionFalse, tunnelReady.Reason, tunnelReady.Message)
		case !deploymentReady:
			setReady(&current.Status.Conditions, current.Generation, metav1.ConditionFalse, tunnelsv1alpha1.ReasonWaitingForDeployment, "Waiting for the tunnel agent Deployment to become available.")
		case tunnelReady != nil && tunnelReady.Status == metav1.ConditionTrue:
			setReady(&current.Status.Conditions, current.Generation, metav1.ConditionTrue, tunnelsv1alpha1.ReasonReady, "Tunnel is ready.")
		default:
			setReady(&current.Status.Conditions, current.Generation, metav1.ConditionFalse, tunnelsv1alpha1.ReasonWaitingForTunnel, "Waiting for the rstream tunnel to become ready.")
		}
	})
}

func (r *RstreamTunnelReconciler) finalize(ctx context.Context, tunnel *tunnelsv1alpha1.RstreamTunnel) error {
	if !controllerutil.ContainsFinalizer(tunnel, tunnelFinalizer) {
		return nil
	}
	_ = patchTunnelStatus(ctx, r.Client, tunnel, func(current *tunnelsv1alpha1.RstreamTunnel) {
		setReady(&current.Status.Conditions, current.Generation, metav1.ConditionFalse, tunnelsv1alpha1.ReasonFinalizing, "Deleting managed tunnel resources.")
	})
	names := resources.NamesFor(tunnel)
	for _, obj := range []client.Object{
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: names.Deployment, Namespace: tunnel.Namespace}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: names.ConfigMap, Namespace: tunnel.Namespace}},
		&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: names.RoleBinding, Namespace: tunnel.Namespace}},
		&rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: names.Role, Namespace: tunnel.Namespace}},
		&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: names.ServiceAccount, Namespace: tunnel.Namespace}},
	} {
		if err := r.Delete(ctx, obj); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	var latest tunnelsv1alpha1.RstreamTunnel
	if err := r.Get(ctx, types.NamespacedName{Namespace: tunnel.Namespace, Name: tunnel.Name}, &latest); err != nil {
		return client.IgnoreNotFound(err)
	}
	if latest.UID != tunnel.UID || latest.DeletionTimestamp.IsZero() || !controllerutil.RemoveFinalizer(&latest, tunnelFinalizer) {
		return nil
	}
	return r.Update(ctx, &latest)
}

func (r *RstreamTunnelReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&tunnelsv1alpha1.RstreamTunnel{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.ConfigMap{}).
		Owns(&corev1.ServiceAccount{}).
		Owns(&rbacv1.Role{}).
		Owns(&rbacv1.RoleBinding{}).
		Watches(&tunnelsv1alpha1.RstreamConnection{}, handler.EnqueueRequestsFromMapFunc(r.mapConnectionToTunnels)).
		Watches(&corev1.Service{}, handler.EnqueueRequestsFromMapFunc(r.mapServiceToTunnels)).
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.mapSecretToTunnels)).
		Complete(r)
}

func (r *RstreamTunnelReconciler) mapConnectionToTunnels(ctx context.Context, obj client.Object) []reconcile.Request {
	var tunnels tunnelsv1alpha1.RstreamTunnelList
	if err := r.List(ctx, &tunnels, client.InNamespace(obj.GetNamespace())); err != nil {
		return nil
	}
	requests := make([]reconcile.Request, 0)
	for _, tunnel := range tunnels.Items {
		if connectionName(&tunnel) == obj.GetName() {
			requests = append(requests, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: tunnel.Namespace, Name: tunnel.Name}})
		}
	}
	return requests
}

func (r *RstreamTunnelReconciler) mapServiceToTunnels(ctx context.Context, obj client.Object) []reconcile.Request {
	var tunnels tunnelsv1alpha1.RstreamTunnelList
	if err := r.List(ctx, &tunnels); err != nil {
		return nil
	}
	requests := make([]reconcile.Request, 0)
	for _, tunnel := range tunnels.Items {
		targetNamespace := serviceNamespace(&tunnel)
		if targetNamespace == obj.GetNamespace() && tunnel.Spec.Target.Service.Name == obj.GetName() {
			requests = append(requests, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: tunnel.Namespace, Name: tunnel.Name}})
		}
	}
	return requests
}

func (r *RstreamTunnelReconciler) mapSecretToTunnels(ctx context.Context, obj client.Object) []reconcile.Request {
	var connections tunnelsv1alpha1.RstreamConnectionList
	if err := r.List(ctx, &connections, client.InNamespace(obj.GetNamespace())); err != nil {
		return nil
	}
	referencedConnections := map[string]struct{}{}
	for _, connection := range connections.Items {
		if connectionReferencesSecret(&connection, obj.GetName()) {
			referencedConnections[connection.Name] = struct{}{}
		}
	}
	var tunnels tunnelsv1alpha1.RstreamTunnelList
	if err := r.List(ctx, &tunnels, client.InNamespace(obj.GetNamespace())); err != nil {
		return nil
	}
	requests := make([]reconcile.Request, 0)
	for _, tunnel := range tunnels.Items {
		g := tunnel.Spec.GuestAccess()
		policy := g != nil && g.PolicySecretRef != nil && g.PolicySecretRef.Name == obj.GetName()
		if _, ok := referencedConnections[connectionName(&tunnel)]; ok || policy {
			requests = append(requests, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: tunnel.Namespace, Name: tunnel.Name}})
		}
	}
	return requests
}

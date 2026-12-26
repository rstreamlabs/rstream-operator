// See LICENSE file in the project root for license information.

package controller

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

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
	"k8s.io/apimachinery/pkg/util/intstr"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestTunnelReconcilerCreatesAgentResources(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)
	tunnel := &tunnelsv1alpha1.RstreamTunnel{
		TypeMeta: metav1.TypeMeta{APIVersion: tunnelsv1alpha1.GroupVersion.String(), Kind: "RstreamTunnel"},
		ObjectMeta: metav1.ObjectMeta{
			Name:       "web",
			Namespace:  "demo",
			Generation: 1,
			UID:        types.UID("uid-1"),
		},
		Spec: tunnelsv1alpha1.RstreamTunnelSpec{
			Target: tunnelsv1alpha1.RstreamTunnelTarget{
				Service: tunnelsv1alpha1.ServiceTarget{Name: "web", Port: intstr.FromString("http")},
			},
			Protocol: tunnelsv1alpha1.ProtocolHTTP,
			HTTP: &tunnelsv1alpha1.HTTPSpec{
				Version: tunnelsv1alpha1.HTTPVersion11,
			},
		},
	}
	connection := &tunnelsv1alpha1.RstreamConnection{
		ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "demo", Generation: 1},
		Spec: tunnelsv1alpha1.RstreamConnectionSpec{
			ProjectEndpoint: "abc12345",
			TokenSecretRef: &tunnelsv1alpha1.SecretKeyRef{
				Name: "rstream-token",
				Key:  "token",
			},
		},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "rstream-token", Namespace: "demo", ResourceVersion: "1"},
		Data:       map[string][]byte{"token": []byte("secret")},
	}
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "demo"},
		Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{{Name: "http", Port: 8080, Protocol: corev1.ProtocolTCP}},
		},
	}
	k8sClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&tunnelsv1alpha1.RstreamTunnel{}, &tunnelsv1alpha1.RstreamConnection{}).
		WithObjects(tunnel, connection, secret, svc).
		Build()
	reconciler := &RstreamTunnelReconciler{
		Client:             k8sClient,
		Scheme:             scheme,
		AgentImage:         "example.com/rstream-operator:test",
		ConnectionResolver: fakeConnectionResolver{resolution: connectionResolution{Engine: "abc12345.c.example.com:443", APIURL: defaultAPIURL, ProjectID: "project-id", ProjectEndpoint: "abc12345"}},
	}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "demo", Name: "web"}}
	result, err := reconciler.Reconcile(ctx, req)
	if err != nil {
		t.Fatalf("first Reconcile() error = %v", err)
	}
	if !result.IsZero() {
		t.Fatalf("first Reconcile() result = %#v, want zero", result)
	}
	result, err = reconciler.Reconcile(ctx, req)
	if err != nil {
		t.Fatalf("second Reconcile() error = %v", err)
	}
	if !result.IsZero() {
		t.Fatalf("second Reconcile() result = %#v, want zero", result)
	}
	names := resources.NamesFor(tunnel)
	var cm corev1.ConfigMap
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: "demo", Name: names.ConfigMap}, &cm); err != nil {
		t.Fatalf("ConfigMap not created: %v", err)
	}
	if cm.Data[resources.ConfigFileName] == "" {
		t.Fatalf("agent config is empty")
	}
	if !strings.Contains(cm.Data[resources.ConfigFileName], "engine: abc12345.c.example.com:443") {
		t.Fatalf("agent config does not contain resolved engine:\n%s", cm.Data[resources.ConfigFileName])
	}
	var dep appsv1.Deployment
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: "demo", Name: names.Deployment}, &dep); err != nil {
		t.Fatalf("Deployment not created: %v", err)
	}
	if dep.Spec.Template.Spec.Containers[0].Image != "example.com/rstream-operator:test" {
		t.Fatalf("agent image = %q", dep.Spec.Template.Spec.Containers[0].Image)
	}
	if dep.Spec.Template.Spec.ServiceAccountName != names.ServiceAccount {
		t.Fatalf("service account = %q, want %q", dep.Spec.Template.Spec.ServiceAccountName, names.ServiceAccount)
	}
	var updated tunnelsv1alpha1.RstreamTunnel
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: "demo", Name: "web"}, &updated); err != nil {
		t.Fatalf("Tunnel get failed: %v", err)
	}
	if updated.Status.Target != "web.demo.svc:8080" {
		t.Fatalf("status.target = %q", updated.Status.Target)
	}
	if updated.Status.Hostname != "" {
		t.Fatalf("hostname before the first connection = %q, want empty", updated.Status.Hostname)
	}
	// Learning the serving hostname must not change the workload configuration
	// and restart the agent that just established the tunnel.
	beforeHash := dep.Spec.Template.Annotations[resources.AnnotationConfigHash]
	updated.Status.Hostname = "web.t.public.example"
	updated.Status.ForwardingAddress = "https://web.t.public.example"
	updated.Status.TunnelID = "first"
	if err := k8sClient.Status().Update(ctx, &updated); err != nil {
		t.Fatal(err)
	}
	if _, err := reconciler.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: "demo", Name: names.Deployment}, &dep); err != nil {
		t.Fatal(err)
	}
	if hash := dep.Spec.Template.Annotations[resources.AnnotationConfigHash]; hash == "" || hash != beforeHash {
		t.Fatalf("workload hash changed after connection: %q -> %q", beforeHash, hash)
	}
	if conditionStatus(updated.Status.Conditions, tunnelsv1alpha1.ConditionResolved) != metav1.ConditionTrue {
		t.Fatalf("Resolved condition = %s, want True", conditionStatus(updated.Status.Conditions, tunnelsv1alpha1.ConditionResolved))
	}
	t.Run("guest rotation, withdrawal and recovery", func(t *testing.T) {
		updated.Annotations = map[string]string{tunnelsv1alpha1.GuestRequiredAnnotation: "true"}
		if _, err := reconciler.guestVersion(ctx, &updated); err == nil {
			t.Fatal("pruned guest policy accepted")
		}
		if err := k8sClient.Get(ctx, req.NamespacedName, &updated); err != nil {
			t.Fatal(err)
		}
		policy := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "policy", Namespace: "demo"}, Data: map[string][]byte{"access": []byte("emails: [a@example.org]")}}
		if err := k8sClient.Create(ctx, policy); err != nil {
			t.Fatal(err)
		}
		updated.Spec.HTTP.Auth = &tunnelsv1alpha1.HTTPAuthSpec{Guest: &tunnelsv1alpha1.HTTPGuestSpec{PolicySecretRef: &tunnelsv1alpha1.SecretKeyRef{Name: "policy", Key: "access"}}}
		if err := k8sClient.Update(ctx, &updated); err != nil {
			t.Fatal(err)
		}
		if got := reconciler.mapSecretToTunnels(ctx, policy); len(got) != 1 || got[0] != req {
			t.Fatal("guest watch missing")
		}
		reconcile := func() {
			t.Helper()
			if _, err := reconciler.Reconcile(ctx, req); err != nil {
				t.Fatal(err)
			}
		}
		check := func() string {
			t.Helper()
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(&dep), &dep); err != nil {
				t.Fatal(err)
			}
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(&cm), &cm); err != nil {
				t.Fatal(err)
			}
			pod := dep.Spec.Template.Spec
			agent := pod.Containers[0]
			m := agent.VolumeMounts[len(agent.VolumeMounts)-1]
			v := pod.Volumes[len(pod.Volumes)-1]
			if !slices.Contains(agent.Args, "--require-guest") || !m.ReadOnly || m.Name != "guest" || v.Projected == nil || v.Projected.Sources[0].Secret.Items[0].Key != "access" || dep.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
				t.Fatal("unsafe guest projection")
			}
			if strings.Contains(fmt.Sprint(cm.Data, dep.Spec), "@example.org") {
				t.Fatal("leaked guest values")
			}
			return dep.Spec.Template.Annotations[resources.AnnotationConfigHash]
		}
		reconcile()
		hash := check()
		policy.Data["access"] = []byte("emails: [b@example.org]")
		if err := k8sClient.Update(ctx, policy); err != nil {
			t.Fatal(err)
		}
		reconcile()
		if check() == hash {
			t.Fatal("rotation did not recreate Pod")
		}
		if err := k8sClient.Delete(ctx, policy); err != nil {
			t.Fatal(err)
		}
		reconcile()
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(&dep), &dep); !apierrors.IsNotFound(err) && dep.DeletionTimestamp == nil {
			t.Fatalf("left guest deployment running: %v", err)
		}
		policy.ResourceVersion = ""
		if err := k8sClient.Create(ctx, policy); err != nil {
			t.Fatal(err)
		}
		reconcile()
		check()
	})
}

func TestTunnelReconcilerMarksMissingSecret(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)
	tunnel := &tunnelsv1alpha1.RstreamTunnel{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "demo", Generation: 1},
		Spec: tunnelsv1alpha1.RstreamTunnelSpec{
			Target: tunnelsv1alpha1.RstreamTunnelTarget{
				Service: tunnelsv1alpha1.ServiceTarget{Name: "web", Port: intstr.FromString("http")},
			},
		},
	}
	connection := &tunnelsv1alpha1.RstreamConnection{
		ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "demo", Generation: 1},
		Spec: tunnelsv1alpha1.RstreamConnectionSpec{
			Engine:         "project.c.example.com:443",
			TokenSecretRef: &tunnelsv1alpha1.SecretKeyRef{Name: "missing", Key: "token"},
		},
	}
	k8sClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&tunnelsv1alpha1.RstreamTunnel{}, &tunnelsv1alpha1.RstreamConnection{}).
		WithObjects(tunnel, connection).
		Build()
	reconciler := &RstreamTunnelReconciler{Client: k8sClient, Scheme: scheme, AgentImage: "image"}
	_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "demo", Name: "web"}})
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "demo", Name: "web"}})
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	var updated tunnelsv1alpha1.RstreamTunnel
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: "demo", Name: "web"}, &updated); err != nil {
		t.Fatalf("Tunnel get failed: %v", err)
	}
	if conditionStatus(updated.Status.Conditions, tunnelsv1alpha1.ConditionReady) != metav1.ConditionFalse {
		t.Fatalf("Ready condition = %s, want False", conditionStatus(updated.Status.Conditions, tunnelsv1alpha1.ConditionReady))
	}
	if updated.Status.LastError == "" {
		t.Fatalf("LastError should explain missing secret")
	}
}

func TestTunnelReconcilerKeepsControlPlaneHeadersManagerOnly(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)
	tunnel := &tunnelsv1alpha1.RstreamTunnel{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "demo"}}
	connection := &tunnelsv1alpha1.RstreamConnection{
		ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "demo"},
		Spec: tunnelsv1alpha1.RstreamConnectionSpec{
			ProjectEndpoint: "abc12345",
			TokenSecretRef:  &tunnelsv1alpha1.SecretKeyRef{Name: "credentials", Key: "token"},
			ControlPlaneHeaders: []tunnelsv1alpha1.ControlPlaneHeader{
				{Name: "x-deployment-bypass", ValueSecretRef: tunnelsv1alpha1.SecretKeyRef{Name: "control-plane", Key: "bypass"}},
			},
		},
	}
	credentials := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "credentials", Namespace: "demo", ResourceVersion: "11"},
		Data:       map[string][]byte{"token": []byte("token-value")},
	}
	controlPlane := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "control-plane", Namespace: "demo", ResourceVersion: "22"},
		Data:       map[string][]byte{"bypass": []byte("bypass-value")},
	}
	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(connection, credentials, controlPlane).Build()
	resolver := &capturingConnectionResolver{resolution: connectionResolution{Engine: "abc12345.c.example.com:443"}}
	reconciler := &RstreamTunnelReconciler{Client: k8sClient, Scheme: scheme, ConnectionResolver: resolver}
	resolved, err := reconciler.resolveConnection(ctx, tunnel)
	if err != nil {
		t.Fatalf("resolveConnection() error = %v", err)
	}
	if resolver.token != "token-value" || resolver.headers["x-deployment-bypass"] != "bypass-value" {
		t.Fatalf("unexpected resolver credentials: token=%q headers=%#v", resolver.token, resolver.headers)
	}
	if got, want := strings.Join(resolved.SecretResourceVersions, ","), "credentials:11"; got != want {
		t.Fatalf("SecretResourceVersions = %q, want %q", got, want)
	}
	cfg := resources.BuildAgentConfig(tunnel, resolved.Connection, resources.ResolvedTarget{}, "", resolved.Engine)
	configYAML, err := resources.MarshalAgentConfig(cfg)
	if err != nil {
		t.Fatalf("MarshalAgentConfig() error = %v", err)
	}
	if strings.Contains(configYAML, "bypass-value") || strings.Contains(configYAML, "x-deployment-bypass") {
		t.Fatalf("agent config contains manager-only control plane credentials:\n%s", configYAML)
	}
}

func TestTunnelReconcilerFinalizerDeletesChildren(t *testing.T) {
	ctx := context.Background()
	scheme := testScheme(t)
	tunnel := &tunnelsv1alpha1.RstreamTunnel{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "web",
			Namespace:  "demo",
			UID:        types.UID("uid-1"),
			Finalizers: []string{tunnelFinalizer},
		},
	}
	now := metav1.Now()
	tunnel.DeletionTimestamp = &now
	names := resources.NamesFor(tunnel)
	k8sClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&tunnelsv1alpha1.RstreamTunnel{}, &tunnelsv1alpha1.RstreamConnection{}).
		WithObjects(
			tunnel,
			&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: names.Deployment, Namespace: "demo"}},
			&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: names.ConfigMap, Namespace: "demo"}},
		).
		Build()
	reconciler := &RstreamTunnelReconciler{Client: k8sClient, Scheme: scheme, AgentImage: "image"}
	_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "demo", Name: "web"}})
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	var dep appsv1.Deployment
	err = k8sClient.Get(ctx, types.NamespacedName{Namespace: "demo", Name: names.Deployment}, &dep)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("Deployment get error = %v, want NotFound", err)
	}
}

func TestValidateTunnelSpecPublishedTCP(t *testing.T) {
	port := int32(10042)
	unpublished := false
	for _, test := range []struct {
		name    string
		tunnel  *tunnelsv1alpha1.RstreamTunnel
		wantErr string
	}{
		{name: "ephemeral", tunnel: &tunnelsv1alpha1.RstreamTunnel{Spec: tunnelsv1alpha1.RstreamTunnelSpec{Protocol: tunnelsv1alpha1.ProtocolTCP}}},
		{name: "reserved", tunnel: &tunnelsv1alpha1.RstreamTunnel{Spec: tunnelsv1alpha1.RstreamTunnelSpec{Protocol: tunnelsv1alpha1.ProtocolTCP, TCPPort: &port}}},
		{name: "port without tcp", tunnel: &tunnelsv1alpha1.RstreamTunnel{Spec: tunnelsv1alpha1.RstreamTunnelSpec{Protocol: tunnelsv1alpha1.ProtocolTLS, TCPPort: &port}}, wantErr: "tcpPort requires"},
		{name: "unpublished", tunnel: &tunnelsv1alpha1.RstreamTunnel{Spec: tunnelsv1alpha1.RstreamTunnelSpec{Protocol: tunnelsv1alpha1.ProtocolTCP, Publish: &unpublished}}, wantErr: "requires a published"},
		{name: "hostname", tunnel: &tunnelsv1alpha1.RstreamTunnel{Spec: tunnelsv1alpha1.RstreamTunnelSpec{Protocol: tunnelsv1alpha1.ProtocolTCP, Hostname: "ssh.example.com"}}, wantErr: "does not support hostname"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validateTunnelSpec(test.tunnel)
			if test.wantErr == "" && err != nil {
				t.Fatalf("validateTunnelSpec() error = %v", err)
			}
			if test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("validateTunnelSpec() error = %v, want %q", err, test.wantErr)
			}
		})
	}
}

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme(kubernetes) error = %v", err)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme(apps) error = %v", err)
	}
	if err := rbacv1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme(rbac) error = %v", err)
	}
	if err := tunnelsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme(rstream) error = %v", err)
	}
	return scheme
}

func TestReconcilePreservesRejectionAndIgnoresStaleAgentReadiness(t *testing.T) {
	scheme := testScheme(t)
	obj := &tunnelsv1alpha1.RstreamTunnel{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", Generation: 2}, Status: tunnelsv1alpha1.RstreamTunnelStatus{LastError: "forbidden"}}
	setCondition(&obj.Status.Conditions, 2, tunnelsv1alpha1.ConditionTunnelReady, metav1.ConditionFalse, tunnelsv1alpha1.ReasonTunnelRejected, "forbidden")
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(obj).WithObjects(obj).Build()
	r := RstreamTunnelReconciler{Client: c, Scheme: scheme}
	key := client.ObjectKeyFromObject(obj)
	for _, available := range []bool{false, true} {
		if err := r.markReconciled(t.Context(), obj, resources.ResolvedTarget{}, available); err != nil {
			t.Fatal(err)
		}
		if err := c.Get(t.Context(), key, obj); err != nil {
			t.Fatal(err)
		}
		cond := meta.FindStatusCondition(obj.Status.Conditions, tunnelsv1alpha1.ConditionReady)
		if cond == nil || cond.Reason != tunnelsv1alpha1.ReasonTunnelRejected || obj.Status.LastError != "forbidden" {
			t.Fatalf("terminal rejection lost: %+v", obj.Status)
		}
	}
	stale := obj.DeepCopy()
	stale.Generation--
	if err := r.markTunnelBlocked(t.Context(), stale, tunnelsv1alpha1.ReasonInvalidSpec, "stale"); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(t.Context(), key, obj); err != nil {
		t.Fatal(err)
	}
	if obj.Status.LastError != "forbidden" {
		t.Fatalf("stale controller overwrote current status: %+v", obj.Status)
	}
}

func TestStaleFinalizationPreservesReplacement(t *testing.T) {
	for _, deleting := range []bool{false, true} {
		t.Run(fmt.Sprintf("deleting=%t", deleting), func(t *testing.T) {
			scheme := testScheme(t)
			now := metav1.Now()
			old := &tunnelsv1alpha1.RstreamTunnel{ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: "web", UID: "original", Finalizers: []string{tunnelFinalizer}, DeletionTimestamp: &now}}
			replacement := old.DeepCopy()
			replacement.UID = "replacement"
			if !deleting {
				replacement.DeletionTimestamp = nil
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(replacement).WithObjects(replacement).Build()
			r := &RstreamTunnelReconciler{Client: c, Scheme: scheme}
			var before, after tunnelsv1alpha1.RstreamTunnel
			key := client.ObjectKeyFromObject(replacement)
			if err := c.Get(t.Context(), key, &before); err != nil {
				t.Fatal(err)
			}
			if err := r.finalize(t.Context(), old); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(t.Context(), key, &after); err != nil {
				t.Fatal(err)
			}
			if after.ResourceVersion != before.ResourceVersion || !slices.Contains(after.Finalizers, tunnelFinalizer) {
				t.Fatalf("replacement changed: version %s -> %s, finalizers %v", before.ResourceVersion, after.ResourceVersion, after.Finalizers)
			}
		})
	}
}

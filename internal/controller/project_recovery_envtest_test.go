// See LICENSE file in the project root for license information.

package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	api "github.com/rstreamlabs/rstream-operator/api/v1alpha1"
	"github.com/rstreamlabs/rstream-operator/internal/resources"
	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	controllerconfig "sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

func TestManagerRecoversWhenProjectAPIReturns(t *testing.T) {
	var healthy atomic.Bool
	var calls atomic.Int32
	var rotatedLookups atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") == "Bearer rotated-fixture" {
			rotatedLookups.Add(1)
		}
		if r.Header.Get("Authorization") == "Bearer revoked-fixture" {
			http.Error(w, "revoked credential", http.StatusForbidden)
			return
		}
		if !healthy.Load() {
			http.Error(w, "unavailable", 503)
			return
		}
		fmt.Fprint(w, `{"id":"project","endpoint":"abc12345","routing":"global","domain":"global.example.com","enginePort":443}`)
	}))
	defer server.Close()
	ctx, c, rc, tunnels := startRecoveryManager(t, nil)
	obj := &api.RstreamConnection{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "default"}, Spec: api.RstreamConnectionSpec{ProjectID: "project", APIURL: server.URL, TokenSecretRef: &api.SecretKeyRef{Name: "test", Key: "token"}}}
	secret := &v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default"}, Data: map[string][]byte{"token": []byte("fixture")}}
	if err := c.Create(ctx, secret); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(ctx, obj); err != nil {
		t.Fatal(err)
	}
	service := &v1.Service{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"}, Spec: v1.ServiceSpec{Ports: []v1.ServicePort{{Name: "web", Port: 8080}}}}
	tunnel := &api.RstreamTunnel{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"}, Spec: api.RstreamTunnelSpec{Protocol: api.ProtocolHTTP, Target: api.RstreamTunnelTarget{Service: api.ServiceTarget{Name: "web", Port: intstr.FromString("web")}}}}
	for _, resource := range []client.Object{service, tunnel} {
		if err := c.Create(ctx, resource); err != nil {
			t.Fatal(err)
		}
	}
	observe := func(available bool) {
		t.Helper()
		deadline := time.Now().Add(22 * time.Second)
		for time.Now().Before(deadline) {
			if err := c.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(ctx, client.ObjectKeyFromObject(tunnel), tunnel); err != nil {
				t.Fatal(err)
			}
			connectionReady := meta.FindStatusCondition(obj.Status.Conditions, api.ConditionReady)
			tunnelReady := meta.FindStatusCondition(tunnel.Status.Conditions, api.ConditionReady)
			resolved := meta.FindStatusCondition(tunnel.Status.Conditions, api.ConditionResolved)
			if available {
				if connectionReady != nil && connectionReady.Status == metav1.ConditionTrue && resolved != nil && resolved.Status == metav1.ConditionTrue && tunnel.Status.AgentDeployment != "" {
					return
				}
			} else if connectionReady != nil && tunnelReady != nil && connectionReady.Reason == api.ReasonProjectLookupUnavailable && tunnelReady.Reason == api.ReasonProjectLookupUnavailable {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("available=%t, connection=%+v, tunnel=%+v", available, obj.Status.Conditions, tunnel.Status.Conditions)
	}
	observe(false)
	// Exercise both reconcilers against persisted status. Events caused by the
	// first status updates must not be the only mechanism that can recover.
	for _, reconcile := range []func() (ctrl.Result, error){
		func() (ctrl.Result, error) {
			return rc.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
		},
		func() (ctrl.Result, error) {
			return tunnels.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(tunnel)})
		},
	} {
		res, err := reconcile()
		if err != nil || res.RequeueAfter <= 0 || res.RequeueAfter > 6*time.Second {
			t.Fatalf("scheduled retry=%v, error=%v", res.RequeueAfter, err)
		}
	}
	before := calls.Load()
	healthy.Store(true)
	observe(true)
	if calls.Load() <= before {
		t.Fatal("no project lookup occurred after recovery")
	}

	key := client.ObjectKey{Namespace: tunnel.Namespace, Name: tunnel.Status.AgentDeployment}
	var original appsv1.Deployment
	if err := c.Get(ctx, key, &original); err != nil {
		t.Fatal(err)
	}
	initialHash := original.Spec.Template.Annotations[resources.AnnotationConfigHash]
	if initialHash == "" {
		t.Fatal("deployment has no configuration hash")
	}
	healthy.Store(false)
	secret.Data["token"] = []byte("rotated-fixture")
	if err := c.Update(ctx, secret); err != nil {
		t.Fatal(err)
	}
	observe(false)
	var during appsv1.Deployment
	if err := c.Get(ctx, key, &during); err != nil {
		t.Fatal(err)
	}
	if during.UID != original.UID || during.Spec.Template.Annotations[resources.AnnotationConfigHash] != initialHash {
		t.Fatal("project outage replaced or changed the working Deployment")
	}
	lookupsBeforeRecovery := rotatedLookups.Load()
	healthy.Store(true)
	err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 22*time.Second, true, func(ctx context.Context) (bool, error) {
		var current appsv1.Deployment
		if err := c.Get(ctx, key, &current); err != nil {
			return false, err
		}
		hash := current.Spec.Template.Annotations[resources.AnnotationConfigHash]
		return current.UID == original.UID && hash != "" && hash != initialHash && rotatedLookups.Load() > lookupsBeforeRecovery, nil
	})
	if err != nil {
		t.Fatalf("rotated credential failed to reconcile after project recovery: %v", err)
	}

	// A permanent rejection applies to this credential. A subsequent Secret
	// event must still unblock the connection without editing either CR.
	secret.Data["token"] = []byte("revoked-fixture")
	if err := c.Update(ctx, secret); err != nil {
		t.Fatal(err)
	}
	err = wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 15*time.Second, true, func(ctx context.Context) (bool, error) {
		if err := c.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
			return false, err
		}
		ready := meta.FindStatusCondition(obj.Status.Conditions, api.ConditionReady)
		return ready != nil && ready.Status == metav1.ConditionFalse && ready.Reason == api.ReasonInvalidSpec, nil
	})
	if err != nil {
		t.Fatalf("revoked credential was not reported: %v", err)
	}
	result, err := rc.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
	if err != nil || !result.IsZero() {
		t.Fatalf("rejected credential scheduled a retry: result=%v err=%v", result, err)
	}
	secret.Data["token"] = []byte("valid-replacement")
	if err := c.Update(ctx, secret); err != nil {
		t.Fatal(err)
	}
	observe(true)
}

func startRecoveryManager(t *testing.T, configure func(*rest.Config) *rest.Config) (context.Context, client.Client, *RstreamConnectionReconciler, *RstreamTunnelReconciler) {
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("run make test with envtest assets")
	}
	cluster := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}}
	conf, err := cluster.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cluster.Stop(); err != nil {
			t.Error(err)
		}
	})
	scheme := testScheme(t)
	managerConf := conf
	if configure != nil {
		managerConf = configure(conf)
	}
	// These independent managers reuse controller names in this test process.
	mgr, err := ctrl.NewManager(managerConf, ctrl.Options{
		Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0",
		Controller: controllerconfig.Controller{SkipNameValidation: ptr.To(true)},
	})
	if err != nil {
		t.Fatal(err)
	}
	rc := &RstreamConnectionReconciler{Client: mgr.GetClient(), Scheme: scheme}
	if err = rc.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	tunnels := &RstreamTunnelReconciler{Client: mgr.GetClient(), Scheme: scheme, AgentImage: "fixture/agent:test"}
	if err := tunnels.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	c, err := client.New(conf, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	return ctx, c, rc, tunnels
}

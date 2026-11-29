// See LICENSE file in the project root for license information.

package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	api "github.com/rstreamlabs/rstream-operator/api/v1alpha1"
	"github.com/rstreamlabs/rstream-operator/internal/resources"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Only the manager uses the proxy. The separate client keeps writing to the real
// apiserver while the manager's watches and API calls are disconnected.
func TestManagerConvergesAfterKubernetesWatchOutage(t *testing.T) {
	var proxy *httptest.Server
	var disconnected, expired, snapshot atomic.Bool
	resumed := make(chan struct{})
	ctx, c, _, _ := startRecoveryManager(t, func(conf *rest.Config) *rest.Config {
		target, err := url.Parse(conf.Host)
		if err != nil {
			t.Fatal(err)
		}
		upstream := httputil.NewSingleHostReverseProxy(target)
		upstream.Transport, err = rest.TransportFor(conf)
		if err != nil {
			t.Fatal(err)
		}
		upstream.FlushInterval = -1
		proxy = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if disconnected.Load() {
				select {
				case <-resumed:
				case <-r.Context().Done():
					return
				}
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/services") {
					query := r.URL.Query()
					if rv := query.Get("resourceVersion"); rv != "" && rv != "0" && expired.CompareAndSwap(false, true) {
						status := apierrors.NewResourceExpired("watch history expired during outage").ErrStatus
						status.TypeMeta = metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusGone)
						_ = json.NewEncoder(w).Encode(status)
						return
					}
					if expired.Load() && (query.Get("watch") != "true" || query.Get("sendInitialEvents") == "true") {
						snapshot.Store(true)
					}
				}
			}
			upstream.ServeHTTP(w, r)
		}))
		t.Cleanup(proxy.Close)
		return &rest.Config{Host: proxy.URL}
	})
	waitFor := func(description string, cond wait.ConditionWithContextFunc) {
		t.Helper()
		if err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 40*time.Second, true, cond); err != nil {
			t.Fatalf("%s: %v (expired=%t snapshot=%t)", description, err, expired.Load(), snapshot.Load())
		}
	}
	metadata := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: "default"} }
	service := func(port int32) *corev1.Service {
		return &corev1.Service{ObjectMeta: metadata("origin"), Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "web", Port: port}}}}
	}
	tunnel := func(name string) *api.RstreamTunnel {
		return &api.RstreamTunnel{ObjectMeta: metadata(name), Spec: api.RstreamTunnelSpec{Protocol: api.ProtocolHTTP, Target: api.RstreamTunnelTarget{Service: api.ServiceTarget{Name: "origin", Port: intstr.FromString("web")}}}}
	}
	create := func(obj client.Object) {
		t.Helper()
		if err := c.Create(ctx, obj); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(obj client.Object) {
		t.Helper()
		if err := c.Delete(ctx, obj); err != nil {
			t.Fatal(err)
		}
	}
	originalService, stable, removed := service(8080), tunnel("stable"), tunnel("removed")
	missingService, unresolved := service(8081), tunnel("unresolved")
	missingService.Name = "missing"
	unresolved.Spec.Target.Service.Name = missingService.Name
	create(&corev1.Secret{ObjectMeta: metadata("token"), Data: map[string][]byte{"token": []byte("fixture")}})
	create(&api.RstreamConnection{ObjectMeta: metadata("default"), Spec: api.RstreamConnectionSpec{Engine: "project.c.example.com:443", TokenSecretRef: &api.SecretKeyRef{Name: "token", Key: "token"}}})
	create(originalService)
	create(missingService)
	create(unresolved)
	create(stable)
	create(removed)
	awaitTarget := func(obj *api.RstreamTunnel, address string) *appsv1.Deployment {
		t.Helper()
		var dep appsv1.Deployment
		waitFor(obj.Name+" targets "+address, func(ctx context.Context) (bool, error) {
			var current api.RstreamTunnel
			if err := c.Get(ctx, client.ObjectKeyFromObject(obj), &current); err != nil {
				return false, err
			}
			if current.Status.Target != address {
				return false, nil
			}
			err := c.Get(ctx, client.ObjectKey{Namespace: obj.Namespace, Name: resources.NamesFor(obj).Deployment}, &dep)
			return err == nil, client.IgnoreNotFound(err)
		})
		return &dep
	}
	before := awaitTarget(stable, "origin.default.svc:8080")
	old := awaitTarget(removed, "origin.default.svc:8080")
	originalUnresolved := awaitTarget(unresolved, "missing.default.svc:8081")
	disconnected.Store(true)
	proxy.CloseClientConnections()
	remove(removed)
	remove(missingService)
	remove(originalService)
	create(service(9090))
	added := tunnel("added")
	create(added)
	// The API accepted the new intent, but the manager still has the old cache.
	var dep appsv1.Deployment
	if err := c.Get(ctx, client.ObjectKey{Namespace: added.Namespace, Name: resources.NamesFor(added).Deployment}, &dep); !apierrors.IsNotFound(err) {
		t.Fatalf("new workload during outage: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(old), &dep); err != nil {
		t.Fatalf("old workload during outage: %v", err)
	}
	close(resumed)
	after := awaitTarget(stable, "origin.default.svc:9090")
	awaitTarget(added, "origin.default.svc:9090")
	if after.UID != before.UID || after.Spec.Template.Annotations[resources.AnnotationConfigHash] == before.Spec.Template.Annotations[resources.AnnotationConfigHash] {
		t.Fatal("surviving Deployment should update its configuration in place")
	}
	waitFor("removed tunnel finalized and workload deleted", func(ctx context.Context) (bool, error) {
		for _, obj := range []client.Object{removed, old} {
			err := c.Get(ctx, client.ObjectKeyFromObject(obj), obj)
			if !apierrors.IsNotFound(err) {
				return false, err
			}
		}
		return true, nil
	})
	waitFor("surviving tunnel reports deleted Service", func(ctx context.Context) (bool, error) {
		var current api.RstreamTunnel
		if err := c.Get(ctx, client.ObjectKeyFromObject(unresolved), &current); err != nil {
			return false, err
		}
		ready := meta.FindStatusCondition(current.Status.Conditions, api.ConditionReady)
		return ready != nil && ready.Status == metav1.ConditionFalse && ready.Reason == api.ReasonServiceMissing, nil
	})
	if err := c.Get(ctx, client.ObjectKeyFromObject(originalUnresolved), &dep); err != nil || dep.UID != originalUnresolved.UID {
		t.Fatalf("missing Service should retain its agent Deployment: %v", err)
	}
	if !expired.Load() || !snapshot.Load() {
		t.Fatal("Service informer did not recover from expired history via a new snapshot")
	}
}

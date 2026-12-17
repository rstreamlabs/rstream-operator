#!/usr/bin/env bash
# See LICENSE file in the project root for license information.
# Exercise one locally built image in an isolated cluster. No hosted credentials.
set -euo pipefail
: "${RSTREAM_OPERATOR_IMAGE:?set to the locally built candidate image}"
cd "$(dirname "$0")/.."
umask 077
fixture=$(mktemp -d)
cluster="recovery-$(openssl rand -hex 5)"
export KUBECONFIG="$fixture/kubeconfig"
cleanup() {
  kind delete cluster --name "$cluster" >/dev/null
  rm -rf "$fixture"
}
trap cleanup EXIT
node=kindest/node:v1.36.1@sha256:3489c7674813ba5d8b1a9977baea8a6e553784dab7b84759d1014dbd78f7ebd5
kind create cluster --name "$cluster" --kubeconfig "$KUBECONFIG" --image "$node" --wait 2m
# Import immutable dependencies under cluster-local names. All tags live solely
# inside this cluster, including the one for the candidate.
load_image() {
  local source=$1 dest=$2
  docker image inspect "$source" >/dev/null 2>&1 || docker pull "$source" >/dev/null
  local tag="recovery-$cluster:${dest%%:*}"
  docker tag "$source" "$tag"
  local arch
  arch=$(docker image inspect --format '{{.Architecture}}' "$tag")
  if ! docker image save --platform "linux/$arch" "$tag" |
      docker exec -i "$cluster-control-plane" ctr -n k8s.io images import --platform "linux/$arch" -; then
    docker image rm "$tag"
    return 1
  fi
  docker image rm "$tag" >/dev/null
  docker exec "$cluster-control-plane" ctr -n k8s.io images tag "docker.io/library/$tag" "docker.io/library/$dest" >/dev/null
}
load_image "$RSTREAM_OPERATOR_IMAGE" recovery-operator:local
load_image python@sha256:9ef1a599f863231c3d91e941389bfdc4a2d6070557243d54df1a4e57015b960e recovery-fixture:local
load_image rstream/rstream-engine-ce@sha256:aa4eb38c564ea9d7c457587271e2640fb9a5bf08c373795a7c2b470676ca703e recovery-engine:local
helm install operator "${RSTREAM_OPERATOR_CHART:-./charts/rstream-operator}" --namespace rstream-system --create-namespace \
  --set image.repository=recovery-operator --set image.tag=local --wait --timeout 2m
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -sha256 -subj '/CN=abc12345.default.svc.cluster.local' \
  -addext 'subjectAltName=DNS:abc12345.default.svc.cluster.local,DNS:*.t.abc12345.default.svc.cluster.local' \
  -keyout "$fixture/key" -out "$fixture/ca.pem" 2>/dev/null
python3 hack/recovery/fixture.py credentials "$fixture"
kubectl create secret generic recovery --from-file="$fixture/token" --from-file="$fixture/origin"
kubectl create secret generic recovery-engine --from-file="$fixture/key" --from-file="$fixture/ca.pem" --from-file="$fixture/signing"
kubectl create configmap fixture-ca --from-file="$fixture/ca.pem"
kubectl create configmap fixture --from-file=hack/recovery/fixture.py --from-file=hack/recovery/engine.yaml
kubectl apply -f hack/recovery/cluster.yaml
kubectl wait --for=condition=Ready pod/fixture --timeout=90s
kubectl exec fixture -- python /fixture/fixture.py check-outage
kubectl apply -f hack/recovery/resources.yaml
for resource in rstreamconnection/default rstreamtunnel/web; do
  kubectl wait --for='jsonpath={.status.conditions[?(@.type=="Ready")].reason}=ProjectLookupUnavailable' "$resource" --timeout=90s
done
kubectl exec fixture -- touch /tmp/online
kubectl wait --for=condition=Ready rstreamconnection/default --timeout=90s
kubectl wait --for=condition=Resolved rstreamtunnel/web --timeout=90s
pod() { kubectl get pods -l rstream.io/tunnel-name=web -o jsonpath='{.items[0].metadata.name}'; }
wait_for() {
  local end=$((SECONDS + 150))
  until "$@" >/dev/null 2>&1; do
    if ((SECONDS >= end)); then
      kubectl get pods,deploy,rstreamconnections,rstreamtunnels -A
      kubectl logs -l rstream.io/tunnel-name=web --tail=25
      kubectl logs deployment/engine --tail=10 --pod-running-timeout=5s || true
      echo "Timed out waiting for $1" >&2
      return 1
    fi
    sleep 1
  done
}
agent_pod_exists() { [[ -n $(pod) ]]; }
wait_for agent_pod_exists
agent=$(pod)
uid=$(kubectl get pod "$agent" -o jsonpath='{.metadata.uid}')
assert_online() {
  kubectl wait --for=condition=Ready rstreamtunnel/web --timeout=120s
  wait_for kubectl exec fixture -- python /fixture/fixture.py probe
  test "$(kubectl get pod "$agent" -o jsonpath='{.metadata.uid}/{.status.containerStatuses[0].restartCount}')" = "$uid/0"
}
timed_out() {
  local count
  count=$(kubectl logs "$agent" | grep -Ec 'Tunnel disconnected; retrying.*(context deadline exceeded|i/o timeout)' || true)
  [[ $count -ge $1 ]] && kubectl logs fixture -c timeout | grep -F 'client ended an unanswered handshake' >/dev/null
}
select_engine() { kubectl patch service abc12345 --type=merge -p "{\"spec\":{\"selector\":{\"app\":\"$1\"}}}"; }
for ((i=0;i<2;i++)); do
  wait_for timed_out "$((i + 1))"
  kubectl scale deployment/engine --replicas=1
  select_engine engine
  assert_online
  select_engine fixture
  kubectl scale deployment/engine --replicas=0
  kubectl wait --for=condition=Ready=False rstreamtunnel/web --timeout=90s
done
check_backoff() { kubectl logs "$agent" | python3 hack/recovery/fixture.py check-backoff; }
wait_for check_backoff
# Keep the isolated Pod object until kubelet has recorded the process exit.
test -z "$(kubectl get pod "$agent" -o jsonpath='{.metadata.finalizers[*]}')"
kubectl patch pod "$agent" --type=merge -p '{"metadata":{"finalizers":["tests.rstream.io/observe-exit"]}}'
grace=$(kubectl get pod "$agent" -o jsonpath='{.spec.terminationGracePeriodSeconds}')
kubectl delete rstreamtunnel/web --wait=false
kubectl wait --for="jsonpath={.metadata.deletionTimestamp}" "pod/$agent" --timeout=45s
kubectl wait --for="jsonpath={.status.containerStatuses[0].state.terminated.exitCode}=0" "pod/$agent" --timeout="$((grace + 5))s"
kubectl patch pod "$agent" --type=json -p='[{"op":"test","path":"/metadata/finalizers/0","value":"tests.rstream.io/observe-exit"},{"op":"remove","path":"/metadata/finalizers/0"}]'
kubectl wait --for=delete "pod/$agent" --timeout=90s
kubectl wait --for=delete rstreamtunnel/web --timeout=30s
kubectl scale deployment/engine --replicas=1
kubectl rollout status deployment/engine --timeout=90s
select_engine engine
wait_for kubectl exec fixture -- python /fixture/fixture.py offline
test -z "$(kubectl get pods -l rstream.io/tunnel-name=web -o name)"
echo "The agent exited with code zero during retry and the deleted route stayed offline after Engine recovery."

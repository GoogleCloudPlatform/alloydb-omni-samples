#!/usr/bin/env bash
# End-to-end check for `adbo cluster read-pool` against a real AlloyDB Omni
# operator. hack/e2e.sh covers the cluster verbs; this covers read pools.
#
#   ADBO=./adbo NAMESPACE=omni-test VERSION=18.4.0 ./hack/read-pool-e2e.sh
#
# Three things here cannot be checked against a fake client, because they are
# the operator's behaviour rather than adbo's:
#
#   - the condition types really are Available and Streaming, so adbo's wait
#     watches names that exist;
#   - a pool created with no sizing of its own inherits the primary's, rather
#     than being rejected or quietly defaulted to something else;
#   - the Read-Only endpoint carries a port, which the deprecated scalar on
#     DBCluster did not.
#
# Sizing, and why the defaults are small: a pool costs the primary's resources
# again for every node, plus a separate node-manager pod per node. A 3-node
# pool on a 1-CPU primary asks for roughly 4 CPUs and 6 pods. The defaults fit
# a 4-CPU development box; raise them where there is room.
#
# CLUSTER_MEMORY must stay at or above 2Gi. At 1Gi the database container is
# OOM-killed and crashloops, and -- note for anyone debugging that -- the
# operator reports it as "[DBSE0085] Platform: Pod is unschedulable", though
# the pod's own events show it scheduled and then killed.
#
# WAIT_TIMEOUT is the seconds to allow for any one phase change. Pools pull
# their own images, so the default is higher than e2e.sh's.
#
# Creates a uniquely named cluster and removes it again. Existing clusters and
# pools are never touched.
set -euo pipefail

ADBO="${ADBO:-adbo}"
NAMESPACE="${NAMESPACE:-default}"
VERSION="${VERSION:-}"
CLUSTER="${CLUSTER:-adbo-rp-$$}"
POOL="${POOL:-reads-1}"
POOL_NODES="${POOL_NODES:-1}"
CLUSTER_CPU="${CLUSTER_CPU:-500m}"
CLUSTER_MEMORY="${CLUSTER_MEMORY:-2Gi}"
WAIT_TIMEOUT="${WAIT_TIMEOUT:-900}"

# adbo's own --timeout defaults to 30 minutes, so without this a wedged pool
# would hang a blocking verb -- cleanup included -- for half an hour.
ADBO_TIMEOUT=(--timeout "${WAIT_TIMEOUT}s")

POD_LABEL="alloydbomni.internal.dbadmin.goog/dbcluster=$CLUSTER"

if [[ -z "$VERSION" ]]; then
  echo "VERSION is required; ask the operator which ones it serves:" >&2
  echo "  kubectl get dbclusters -A -o jsonpath='{.items[*].spec.databaseVersion}'" >&2
  exit 2
fi

step=0
say() { step=$((step + 1)); printf '\n=== %d. %s\n' "$step" "$1"; }
fail() { printf '    FAIL: %s\n' "$1" >&2; exit 1; }
ok() { printf '    ok: %s\n' "$1"; }

# On any failure, show the pods and the scheduling events. The operator reports
# only "0/N DBNodes are ready", and on a box this size the reason is usually
# capacity -- which is visible here and nowhere in the DBInstance.
diagnose() {
  printf '    --- pool pods:\n'
  kubectl get pods -n "$NAMESPACE" -o wide 2>/dev/null | grep -E "NAME|$POOL" || true
  printf '    --- scheduling events:\n'
  kubectl get events -n "$NAMESPACE" --field-selector reason=FailedScheduling 2>/dev/null | tail -5 || true
}
trap diagnose ERR

cleanup() {
  local rc=$?
  printf '\n=== cleanup\n'
  if kubectl get dbinstance "$POOL" -n "$NAMESPACE" >/dev/null 2>&1; then
    "$ADBO" cluster read-pool delete "$POOL" --dbcluster "$CLUSTER" -n "$NAMESPACE" -y "${ADBO_TIMEOUT[@]}" >/dev/null 2>&1 || true
  fi
  if kubectl get dbcluster "$CLUSTER" -n "$NAMESPACE" >/dev/null 2>&1; then
    "$ADBO" cluster delete "$CLUSTER" -n "$NAMESPACE" -y "${ADBO_TIMEOUT[@]}" >/dev/null 2>&1 || true
  fi
  kubectl delete secret "db-pw-${CLUSTER}" -n "$NAMESPACE" --ignore-not-found >/dev/null 2>&1 || true
  # Same as e2e.sh: the operator's per-cluster TLS secrets carry no
  # ownerReferences, so nothing collects them when the DBCluster goes. The
  # label is unique to this run, so this cannot reach another cluster's.
  kubectl delete secrets -n "$NAMESPACE" -l "$POD_LABEL" >/dev/null 2>&1 || true
  [[ $rc -eq 0 ]] && printf '\nPASS: read pools behaved against the live operator\n'
  exit $rc
}
trap cleanup EXIT

pool_field() { kubectl get dbinstance "$POOL" -n "$NAMESPACE" -o jsonpath="{$1}" 2>/dev/null || true; }
pool_cond() { kubectl get dbinstance "$POOL" -n "$NAMESPACE" -o jsonpath="{.status.conditions[?(@.type==\"$1\")].status}" 2>/dev/null || true; }
pool_pods() { kubectl get pods -n "$NAMESPACE" --no-headers -l "$POD_LABEL" 2>/dev/null | grep -c "$POOL" || true; }

say "create the parent cluster ($CLUSTER_CPU CPU, $CLUSTER_MEMORY)"
"$ADBO" cluster create "$CLUSTER" -n "$NAMESPACE" --version "$VERSION" \
  --cpu "$CLUSTER_CPU" --memory "$CLUSTER_MEMORY" "${ADBO_TIMEOUT[@]}"
ok "cluster is ready"

say "read-pool create (no sizing of its own: must inherit the primary's)"
"$ADBO" cluster read-pool create "$POOL" --dbcluster "$CLUSTER" -n "$NAMESPACE" \
  --nodes "$POOL_NODES" "${ADBO_TIMEOUT[@]}"

[[ "$(pool_field '.spec.instanceType')" == "ReadPool" ]] ||
  fail "instanceType is '$(pool_field '.spec.instanceType')', want ReadPool"
[[ "$(pool_field '.spec.dbcParent.name')" == "$CLUSTER" ]] ||
  fail "dbcParent.name is '$(pool_field '.spec.dbcParent.name')', want $CLUSTER"
[[ "$(pool_field '.spec.nodeCount')" == "$POOL_NODES" ]] ||
  fail "nodeCount is '$(pool_field '.spec.nodeCount')', want $POOL_NODES"
ok "instanceType, dbcParent and nodeCount are as written"

# The inheritance story rests on this: adbo leaves spec.resources out and the
# operator copies the primary's. Were it rejected or defaulted instead, the
# pool's pods would not match the primary.
[[ -z "$(pool_field '.spec.resources.memory')" ]] ||
  fail "spec.resources.memory is '$(pool_field '.spec.resources.memory')'; adbo should have left the block out"
ok "spec.resources was left out, as intended"

say "the pool's containers really did inherit the primary's sizing"
primary_cpu="$(kubectl get dbcluster "$CLUSTER" -n "$NAMESPACE" -o jsonpath='{.spec.primarySpec.resources.cpu}')"
for pod in $(kubectl get pods -n "$NAMESPACE" --no-headers -l "$POD_LABEL" -o custom-columns=:.metadata.name | grep "${POOL}-[0-9]" || true); do
  got="$(kubectl get pod "$pod" -n "$NAMESPACE" \
    -o jsonpath='{range .spec.containers[?(@.name=="database")]}{.resources.requests.cpu}{end}' 2>/dev/null || true)"
  [[ "$got" == "$primary_cpu" ]] ||
    fail "$pod asks for '$got' CPU, want the primary's '$primary_cpu'"
done
ok "pool containers request the primary's $primary_cpu"

say "the conditions really are named Available and Streaming"
# These names came from the CRD's printer columns. If either is wrong, adbo's
# wait would hang until --timeout on a perfectly healthy pool.
[[ "$(pool_cond Available)" == "True" ]] ||
  fail "Available is '$(pool_cond Available)' after a finished wait, want True"
[[ "$(pool_cond Streaming)" == "True" ]] ||
  fail "Streaming is '$(pool_cond Streaming)' after a finished wait, want True"
ok "both conditions exist and are True once adbo's wait returned"

say "the pool is actually running nodes"
nodes="$(pool_pods)"
[[ "$nodes" -ge 1 ]] || fail "no pods for pool $POOL; the pool exists only on paper"
ok "$nodes pod(s) for the pool"

say "read-pool list reports the pool and its Read-Only endpoint"
out="$("$ADBO" cluster read-pool list --dbcluster "$CLUSTER" -n "$NAMESPACE")"
grep -q "$POOL" <<<"$out" || fail "list does not show $POOL: $out"
endpoint="$(kubectl get dbinstance "$POOL" -n "$NAMESPACE" \
  -o jsonpath='{range .status.endpoints[?(@.name=="Read-Only")]}{.value}{end}' 2>/dev/null || true)"
if [[ -z "$endpoint" ]]; then
  printf '    WARN: no Read-Only endpoint yet (the operator may still be publishing it)\n'
else
  grep -q ':' <<<"$endpoint" || fail "endpoint '$endpoint' carries no port"
  ok "endpoint $endpoint carries host:port"
fi

# The scale steps use --no-wait and assert spec.nodeCount, which is what scale
# writes. Waiting for added nodes to become ready needs capacity for them, and
# create above already covers the wait path.
say "read-pool scale up"
"$ADBO" cluster read-pool scale "$POOL" --dbcluster "$CLUSTER" -n "$NAMESPACE" --nodes 3 --no-wait
[[ "$(pool_field '.spec.nodeCount')" == "3" ]] ||
  fail "nodeCount is '$(pool_field '.spec.nodeCount')' after scaling up, want 3"
ok "nodeCount is 3"

say "scaling to the count it already has changes nothing"
out="$("$ADBO" cluster read-pool scale "$POOL" --dbcluster "$CLUSTER" -n "$NAMESPACE" --nodes 3 --no-wait)"
grep -q 'nothing to do' <<<"$out" || fail "expected a no-op notice, got: $out"
ok "reported as a no-op"

say "scale down (needs -y, since it drops connections)"
"$ADBO" cluster read-pool scale "$POOL" --dbcluster "$CLUSTER" -n "$NAMESPACE" --nodes 1 -y --no-wait
[[ "$(pool_field '.spec.nodeCount')" == "1" ]] ||
  fail "nodeCount is '$(pool_field '.spec.nodeCount')' after scaling down, want 1"
ok "nodeCount is 1"

say "a declined scale-down leaves the pool alone"
if out="$(printf 'n\n' | "$ADBO" cluster read-pool scale "$POOL" --dbcluster "$CLUSTER" -n "$NAMESPACE" --nodes 0 --no-wait 2>&1)"; then
  fail "a declined scale-down exited 0: $out"
fi
[[ "$(pool_field '.spec.nodeCount')" == "1" ]] ||
  fail "a declined scale-down still changed nodeCount to '$(pool_field '.spec.nodeCount')'"
ok "declined, pool unchanged"

say "scale refuses a pool that belongs to another cluster"
if out="$("$ADBO" cluster read-pool scale "$POOL" --dbcluster "not-$CLUSTER" -n "$NAMESPACE" --nodes 2 -y --no-wait 2>&1)"; then
  fail "scaling with the wrong --dbcluster succeeded: $out"
fi
grep -q "$CLUSTER" <<<"$out" || fail "the error does not name the real parent: $out"
ok "refused, naming the real parent"

say "read-pool delete"
"$ADBO" cluster read-pool delete "$POOL" --dbcluster "$CLUSTER" -n "$NAMESPACE" -y "${ADBO_TIMEOUT[@]}"
! kubectl get dbinstance "$POOL" -n "$NAMESPACE" >/dev/null 2>&1 ||
  fail "the DBInstance is still there after delete"
ok "the pool is gone"

say "the cluster itself survived the pool's deletion"
[[ "$(kubectl get dbcluster "$CLUSTER" -n "$NAMESPACE" -o jsonpath='{.status.phase}')" == "DBClusterReady" ]] ||
  fail "the parent cluster is not ready after deleting its pool"
ok "parent cluster is still DBClusterReady"

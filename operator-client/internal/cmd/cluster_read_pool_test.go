package cmd

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	typedfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/GoogleCloudPlatform/alloydb-omni-samples/operator-client/internal/k8s"
	"github.com/GoogleCloudPlatform/alloydb-omni-samples/operator-client/internal/output"
)

// readPoolFakes is crudFakes plus DBInstance: the read-pool verbs read the
// parent DBCluster for inherited sizing and write DBInstances, so the fake
// needs both resources and both list kinds.
func readPoolFakes(t *testing.T, objs ...runtime.Object) (*GlobalOptions, *dynamicfake.FakeDynamicClient) {
	t.Helper()
	scheme := runtime.NewScheme()
	gv := k8s.DBClusterGVR.GroupVersion()
	scheme.AddKnownTypeWithName(gv.WithKind("DBCluster"), &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gv.WithKind("DBClusterList"), &unstructured.UnstructuredList{})
	scheme.AddKnownTypeWithName(gv.WithKind("DBInstance"), &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gv.WithKind("DBInstanceList"), &unstructured.UnstructuredList{})

	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{
			k8s.DBClusterGVR:  "DBClusterList",
			k8s.DBInstanceGVR: "DBInstanceList",
		}, objs...)

	opts := &GlobalOptions{
		Output:  output.OutputTable,
		Yes:     true,
		Timeout: 30 * time.Second,
		NewClients: func() (*k8s.Clients, error) {
			return &k8s.Clients{Dynamic: dyn, Namespace: testNamespace, Context: testContext}, nil
		},
	}
	return opts, dyn
}

// sizedCluster is a DBCluster whose primary has resources to inherit.
func sizedCluster(name string) *unstructured.Unstructured {
	u := testDBCluster(name, clusterReadyPhase)
	_ = unstructured.SetNestedMap(u.Object, map[string]any{
		"cpu":    "4",
		"memory": "32Gi",
		"disks":  []any{map[string]any{"name": defaultDataDiskName, "size": "100Gi"}},
	}, "spec", "primarySpec", "resources")
	return u
}

// readPoolObj is a DBInstance as the operator would store it.
func readPoolObj(pool, parent string, nodes int64, available, streaming string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": k8s.APIVersion,
		"kind":       "DBInstance",
		"metadata":   map[string]any{"name": pool, "namespace": testNamespace},
		"spec": map[string]any{
			"instanceType": readPoolInstanceType,
			"dbcParent":    map[string]any{"name": parent},
			"nodeCount":    nodes,
		},
	}}
	var conds []any
	if available != "" {
		conds = append(conds, map[string]any{"type": availableConditionType, "status": available})
	}
	if streaming != "" {
		conds = append(conds, map[string]any{"type": streamingConditionType, "status": streaming})
	}
	if conds != nil {
		_ = unstructured.SetNestedSlice(u.Object, conds, "status", "conditions")
	}
	return u
}

// shortReadPoolPolling makes the read-pool waits spin fast.
func shortReadPoolPolling(t *testing.T) {
	t.Helper()
	prev := readPoolPollInterval
	readPoolPollInterval = time.Millisecond
	t.Cleanup(func() { readPoolPollInterval = prev })
}

// createdPool reads back the DBInstance a command wrote.
func createdPool(t *testing.T, opts *GlobalOptions, pool string) *unstructured.Unstructured {
	t.Helper()
	c, err := opts.Clients()
	if err != nil {
		t.Fatalf("Clients: %v", err)
	}
	obj, err := c.In(k8s.DBInstanceGVR).Get(context.Background(), pool, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("reading back pool %q: %v", pool, err)
	}
	return obj
}

func TestReadPoolCreateWritesTheOperatorsFields(t *testing.T) {
	opts, _ := readPoolFakes(t, sizedCluster("my-db"))

	out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts), "create", "reads-1", "--dbcluster", "my-db", "--no-wait")
	if err != nil {
		t.Fatalf("create: %v (%s)", err, out)
	}
	obj := createdPool(t, opts, "reads-1")

	if typ, _, _ := unstructured.NestedString(obj.Object, "spec", "instanceType"); typ != "ReadPool" {
		t.Errorf("instanceType = %q, want ReadPool", typ)
	}
	if parent, _, _ := unstructured.NestedString(obj.Object, "spec", "dbcParent", "name"); parent != "my-db" {
		t.Errorf("dbcParent.name = %q, want my-db", parent)
	}
	if nodes, _, _ := unstructured.NestedInt64(obj.Object, "spec", "nodeCount"); nodes != defaultReadPoolNodes {
		t.Errorf("nodeCount = %d, want %d", nodes, defaultReadPoolNodes)
	}
}

func TestReadPoolCreateOmitsResourcesToInheritPrimarySizing(t *testing.T) {
	opts, _ := readPoolFakes(t, sizedCluster("my-db"))

	if out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts),
		"create", "reads-1", "--dbcluster", "my-db", "--no-wait"); err != nil {
		t.Fatalf("create: %v (%s)", err, out)
	}
	obj := createdPool(t, opts, "reads-1")

	// The CRD copies the primary's resources only when the block is absent.
	// Writing an empty or partial one instead would pin the pool to nothing.
	if _, found, _ := unstructured.NestedMap(obj.Object, "spec", "resources"); found {
		t.Error("spec.resources was written; an unsized pool must inherit the primary's")
	}
}

func TestReadPoolCreateFillsTheRestOfResourcesFromThePrimary(t *testing.T) {
	opts, _ := readPoolFakes(t, sizedCluster("my-db"))

	if out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts),
		"create", "reads-1", "--dbcluster", "my-db", "--cpu", "2", "--no-wait"); err != nil {
		t.Fatalf("create: %v (%s)", err, out)
	}
	obj := createdPool(t, opts, "reads-1")

	res, found, _ := unstructured.NestedMap(obj.Object, "spec", "resources")
	if !found {
		t.Fatal("spec.resources missing; --cpu should pin the whole block")
	}
	if cpu, _ := res["cpu"].(string); cpu != "2" {
		t.Errorf("cpu = %q, want the override 2", cpu)
	}
	// The CRD takes the block whole, so the untouched fields have to be
	// carried over from the primary rather than left out.
	if mem, _ := res["memory"].(string); mem != "32Gi" {
		t.Errorf("memory = %q, want the primary's 32Gi", mem)
	}
	if size := primaryDataDiskSize(res); size != "100Gi" {
		t.Errorf("DataDisk size = %q, want the primary's 100Gi", size)
	}
}

func TestReadPoolCreateRejectsNodeCountsTheCRDWouldRefuse(t *testing.T) {
	for _, nodes := range []string{"-1", "21"} {
		t.Run(nodes, func(t *testing.T) {
			opts, _ := readPoolFakes(t, sizedCluster("my-db"))
			out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts),
				"create", "reads-1", "--dbcluster", "my-db", "--nodes", nodes)
			if err == nil {
				t.Fatalf("--nodes %s was accepted (%s)", nodes, out)
			}
			if !strings.Contains(err.Error(), "between 0 and 20") {
				t.Errorf("error = %v, want the accepted range", err)
			}
		})
	}
}

func TestReadPoolCreateZeroNodesIsAllowed(t *testing.T) {
	opts, _ := readPoolFakes(t, sizedCluster("my-db"))

	// The CRD's minimum is 0, which parks a pool without giving up storage.
	if out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts),
		"create", "reads-1", "--dbcluster", "my-db", "--nodes", "0", "--no-wait"); err != nil {
		t.Fatalf("--nodes 0 was refused: %v (%s)", err, out)
	}
	obj := createdPool(t, opts, "reads-1")
	if nodes, _, _ := unstructured.NestedInt64(obj.Object, "spec", "nodeCount"); nodes != 0 {
		t.Errorf("nodeCount = %d, want 0", nodes)
	}
}

func TestReadPoolCreateNotFoundNamesNamespaceAndContext(t *testing.T) {
	opts, _ := readPoolFakes(t)

	_, err := runCRUDCmd(t, newClusterReadPoolCommand(opts), "create", "reads-1", "--dbcluster", "nope")
	if err == nil {
		t.Fatal("creating a pool on a missing cluster succeeded")
	}
	for _, want := range []string{`cluster "nope" not found`, testNamespace, testContext} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %v does not mention %q", err, want)
		}
	}
}

func TestReadPoolCreateDoesNotMistakeMissingCRDsForAMissingCluster(t *testing.T) {
	opts, dyn := readPoolFakes(t)
	// A cluster with no Omni CRDs answers every request with this 404, which
	// apierrors.IsNotFound cannot tell from a missing object.
	dyn.PrependReactor("get", "dbclusters", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewGenericServerResponse(404, "get",
			k8s.DBClusterGVR.GroupResource(), "", "the server could not find the requested resource", 0, false)
	})

	_, err := runCRUDCmd(t, newClusterReadPoolCommand(opts), "create", "reads-1", "--dbcluster", "my-db")
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "use -n to look in another namespace") {
		t.Errorf("a missing CRD was reported as a missing cluster: %v", err)
	}
	if !strings.Contains(err.Error(), "CRDs are not installed") {
		t.Errorf("error = %v, want the missing-CRD explanation", err)
	}
}

func TestReadPoolCreateExistingPoolPointsAtScale(t *testing.T) {
	opts, _ := readPoolFakes(t, sizedCluster("my-db"), readPoolObj("reads-1", "my-db", 2, "True", "True"))

	_, err := runCRUDCmd(t, newClusterReadPoolCommand(opts),
		"create", "reads-1", "--dbcluster", "my-db", "--no-wait")
	if err == nil {
		t.Fatal("creating an existing pool succeeded")
	}
	if !strings.Contains(err.Error(), "read-pool scale") {
		t.Errorf("error = %v, want a pointer to scale", err)
	}
}

func TestReadPoolListShowsOnlyThisClustersPools(t *testing.T) {
	opts, _ := readPoolFakes(t,
		sizedCluster("my-db"),
		readPoolObj("reads-1", "my-db", 2, "True", "True"),
		readPoolObj("reads-2", "other-db", 3, "True", "True"),
	)

	out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts), "list", "--dbcluster", "my-db")
	if err != nil {
		t.Fatalf("list: %v (%s)", err, out)
	}
	if !strings.Contains(out, "reads-1") {
		t.Errorf("list did not show this cluster's pool: %s", out)
	}
	// Pools live in the same namespace as every other cluster's, so the
	// parent filter is the only thing keeping them apart.
	if strings.Contains(out, "reads-2") {
		t.Errorf("list showed another cluster's pool: %s", out)
	}
}

func TestReadPoolListEmptyIsNotAnError(t *testing.T) {
	opts, _ := readPoolFakes(t, sizedCluster("my-db"))

	out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts), "list", "--dbcluster", "my-db")
	if err != nil {
		t.Fatalf("list: %v (%s)", err, out)
	}
	if !strings.Contains(out, "(none)") {
		t.Errorf("list = %q, want the empty marker", out)
	}
}

func TestReadPoolListJSONIsAnArray(t *testing.T) {
	opts, _ := readPoolFakes(t, sizedCluster("my-db"))
	opts.Output = output.OutputJSON

	stdout, _, err := runCRUDCmdSplit(t, newClusterReadPoolCommand(opts), "list", "--dbcluster", "my-db")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	// Scripts should never have to special-case a null for "no pools".
	var pools []readPoolInfo
	if err := json.Unmarshal([]byte(stdout), &pools); err != nil {
		t.Fatalf("stdout is not a JSON array: %v (%q)", err, stdout)
	}
	if len(pools) != 0 {
		t.Errorf("got %d pools, want none", len(pools))
	}
}

func TestReadPoolListReportsEndpointAndConditions(t *testing.T) {
	pool := readPoolObj("reads-1", "my-db", 2, "True", "False")
	_ = unstructured.SetNestedSlice(pool.Object, []any{
		map[string]any{"name": readOnlyEndpointName, "value": "10.0.0.9:5432"},
	}, "status", "endpoints")
	opts, _ := readPoolFakes(t, sizedCluster("my-db"), pool)
	opts.Output = output.OutputJSON

	stdout, _, err := runCRUDCmdSplit(t, newClusterReadPoolCommand(opts), "list", "--dbcluster", "my-db")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var pools []readPoolInfo
	if err := json.Unmarshal([]byte(stdout), &pools); err != nil {
		t.Fatalf("decoding stdout: %v (%q)", err, stdout)
	}
	if len(pools) != 1 {
		t.Fatalf("got %d pools, want 1", len(pools))
	}
	// The endpoint carries host:port, which is what a client needs.
	if pools[0].Endpoint != "10.0.0.9:5432" {
		t.Errorf("endpoint = %q, want 10.0.0.9:5432", pools[0].Endpoint)
	}
	if pools[0].Available != "True" || pools[0].Streaming != "False" {
		t.Errorf("conditions = %q/%q, want True/False", pools[0].Available, pools[0].Streaming)
	}
}

func TestReadPoolScalePatchesNodeCount(t *testing.T) {
	opts, dyn := readPoolFakes(t, sizedCluster("my-db"), readPoolObj("reads-1", "my-db", 2, "True", "True"))

	if out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts),
		"scale", "reads-1", "--dbcluster", "my-db", "--nodes", "4", "--no-wait"); err != nil {
		t.Fatalf("scale: %v (%s)", err, out)
	}
	bodies := patchBodies(dyn)
	if len(bodies) != 1 {
		t.Fatalf("got %d patches, want 1: %v", len(bodies), bodies)
	}
	if !strings.Contains(bodies[0], `"nodeCount":4`) {
		t.Errorf("patch = %s, want nodeCount 4", bodies[0])
	}
}

func TestReadPoolScaleRequiresNodes(t *testing.T) {
	opts, _ := readPoolFakes(t, sizedCluster("my-db"), readPoolObj("reads-1", "my-db", 2, "True", "True"))

	_, err := runCRUDCmd(t, newClusterReadPoolCommand(opts), "scale", "reads-1", "--dbcluster", "my-db")
	if err == nil {
		t.Fatal("scale with no --nodes succeeded")
	}
	if !strings.Contains(err.Error(), "--nodes is required") {
		t.Errorf("error = %v, want the missing-flag explanation", err)
	}
}

func TestReadPoolScaleDownAsksFirst(t *testing.T) {
	opts, dyn := readPoolFakes(t, sizedCluster("my-db"), readPoolObj("reads-1", "my-db", 4, "True", "True"))
	opts.Yes = false

	cmd := newClusterReadPoolCommand(opts)
	cmd.SetIn(strings.NewReader("n\n"))
	_, err := runCRUDCmd(t, cmd, "scale", "reads-1", "--dbcluster", "my-db", "--nodes", "1", "--no-wait")
	if err == nil {
		t.Fatal("a declined scale-down succeeded")
	}
	// Declining is the user's answer, not a malfunction, but it still has to
	// be a non-zero exit so a script does not read it as done.
	if len(patchBodies(dyn)) != 0 {
		t.Error("a declined scale-down still patched the pool")
	}
}

func TestReadPoolScaleUpDoesNotAsk(t *testing.T) {
	opts, dyn := readPoolFakes(t, sizedCluster("my-db"), readPoolObj("reads-1", "my-db", 2, "True", "True"))
	opts.Yes = false

	cmd := newClusterReadPoolCommand(opts)
	// No input at all: adding nodes drops nobody's connections, so it must
	// not stop to ask.
	cmd.SetIn(strings.NewReader(""))
	if out, err := runCRUDCmd(t, cmd, "scale", "reads-1", "--dbcluster", "my-db", "--nodes", "6", "--no-wait"); err != nil {
		t.Fatalf("scale up: %v (%s)", err, out)
	}
	if len(patchBodies(dyn)) != 1 {
		t.Error("scale up did not patch the pool")
	}
}

func TestReadPoolScaleToTheSameCountDoesNothing(t *testing.T) {
	opts, dyn := readPoolFakes(t, sizedCluster("my-db"), readPoolObj("reads-1", "my-db", 3, "True", "True"))

	out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts),
		"scale", "reads-1", "--dbcluster", "my-db", "--nodes", "3")
	if err != nil {
		t.Fatalf("scale: %v (%s)", err, out)
	}
	if !strings.Contains(out, "nothing to do") {
		t.Errorf("output = %q, want the no-op notice", out)
	}
	// A patch here would bump the generation and make the operator reconcile
	// for no reason.
	if len(patchBodies(dyn)) != 0 {
		t.Error("a no-op scale still patched the pool")
	}
}

func TestReadPoolScaleRefusesAnotherClustersPool(t *testing.T) {
	opts, dyn := readPoolFakes(t, sizedCluster("my-db"), readPoolObj("reads-1", "other-db", 2, "True", "True"))

	_, err := runCRUDCmd(t, newClusterReadPoolCommand(opts),
		"scale", "reads-1", "--dbcluster", "my-db", "--nodes", "4")
	if err == nil {
		t.Fatal("scaled a pool belonging to another cluster")
	}
	if !strings.Contains(err.Error(), "other-db") {
		t.Errorf("error = %v, want the real parent named", err)
	}
	if len(patchBodies(dyn)) != 0 {
		t.Error("another cluster's pool was patched")
	}
}

func TestReadPoolDeleteRemovesThePool(t *testing.T) {
	opts, _ := readPoolFakes(t, sizedCluster("my-db"), readPoolObj("reads-1", "my-db", 2, "True", "True"))
	shortReadPoolPolling(t)

	if out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts),
		"delete", "reads-1", "--dbcluster", "my-db"); err != nil {
		t.Fatalf("delete: %v (%s)", err, out)
	}
	c, _ := opts.Clients()
	if _, err := c.In(k8s.DBInstanceGVR).Get(context.Background(), "reads-1", metav1.GetOptions{}); err == nil {
		t.Error("the pool is still there after delete")
	}
}

func TestReadPoolDeleteDeclinedKeepsThePool(t *testing.T) {
	opts, _ := readPoolFakes(t, sizedCluster("my-db"), readPoolObj("reads-1", "my-db", 2, "True", "True"))
	opts.Yes = false

	cmd := newClusterReadPoolCommand(opts)
	cmd.SetIn(strings.NewReader("n\n"))
	_, err := runCRUDCmd(t, cmd, "delete", "reads-1", "--dbcluster", "my-db")
	if err == nil {
		t.Fatal("a declined delete succeeded")
	}
	c, _ := opts.Clients()
	if _, err := c.In(k8s.DBInstanceGVR).Get(context.Background(), "reads-1", metav1.GetOptions{}); err != nil {
		t.Errorf("a declined delete removed the pool: %v", err)
	}
}

func TestReadPoolCreateWaitsForAvailableAndStreaming(t *testing.T) {
	opts, dyn := readPoolFakes(t, sizedCluster("my-db"))
	shortReadPoolPolling(t)

	// Available arrives before Streaming on a real pool: the nodes answer
	// while they are still replaying. Only the second must end the wait.
	var gets int64
	dyn.PrependReactor("get", "dbinstances", func(k8stesting.Action) (bool, runtime.Object, error) {
		if atomic.AddInt64(&gets, 1) < 3 {
			return true, readPoolObj("reads-1", "my-db", 2, "True", "False"), nil
		}
		return true, readPoolObj("reads-1", "my-db", 2, "True", "True"), nil
	})

	out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts), "create", "reads-1", "--dbcluster", "my-db")
	if err != nil {
		t.Fatalf("create: %v (%s)", err, out)
	}
	if !strings.Contains(out, "available and streaming") {
		t.Errorf("output = %q, want the ready line", out)
	}
	if atomic.LoadInt64(&gets) < 3 {
		t.Errorf("the wait ended after %d reads; it should have waited for Streaming", gets)
	}
}

func TestReadPoolWaitTimesOutWithTheLastReport(t *testing.T) {
	opts, dyn := readPoolFakes(t, sizedCluster("my-db"))
	shortReadPoolPolling(t)
	opts.Timeout = 30 * time.Millisecond
	dyn.PrependReactor("get", "dbinstances", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, readPoolObj("reads-1", "my-db", 2, "True", "False"), nil
	})

	_, err := runCRUDCmd(t, newClusterReadPoolCommand(opts), "create", "reads-1", "--dbcluster", "my-db")
	if err == nil {
		t.Fatal("a pool that never streamed was reported as ready")
	}
	if !strings.Contains(err.Error(), "--timeout") {
		t.Errorf("error = %v, want the timeout named", err)
	}
	// The last thing the operator said is the only clue to why it stalled.
	if !strings.Contains(err.Error(), "not streaming yet") {
		t.Errorf("error = %v, want the last report included", err)
	}
}

func TestReadPoolWaitInterruptIsNotATimeout(t *testing.T) {
	opts, dyn := readPoolFakes(t, sizedCluster("my-db"))
	shortReadPoolPolling(t)
	dyn.PrependReactor("get", "dbinstances", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, readPoolObj("reads-1", "my-db", 2, "True", "False"), nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	cmd := newClusterReadPoolCommand(opts)
	cmd.SetContext(ctx)
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()

	_, err := runCRUDCmd(t, cmd, "create", "reads-1", "--dbcluster", "my-db")
	if err == nil {
		t.Fatal("an interrupted wait succeeded")
	}
	// Ctrl+C is not the deadline running out, and saying so would send the
	// user looking for a stall that never happened.
	if strings.Contains(err.Error(), "--timeout") {
		t.Errorf("an interrupt was reported as a timeout: %v", err)
	}
}

func TestReadPoolCreateNoWaitReturnsBeforeTheConditions(t *testing.T) {
	opts, dyn := readPoolFakes(t, sizedCluster("my-db"))
	var gets int64
	dyn.PrependReactor("get", "dbinstances", func(k8stesting.Action) (bool, runtime.Object, error) {
		atomic.AddInt64(&gets, 1)
		return true, readPoolObj("reads-1", "my-db", 2, "False", "False"), nil
	})

	if out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts),
		"create", "reads-1", "--dbcluster", "my-db", "--no-wait"); err != nil {
		t.Fatalf("create --no-wait: %v (%s)", err, out)
	}
	if atomic.LoadInt64(&gets) != 0 {
		t.Errorf("--no-wait read the pool %d times; it should not wait at all", gets)
	}
}

func TestClusterGroupRegistersReadPool(t *testing.T) {
	opts, _ := readPoolFakes(t)

	var found bool
	for _, c := range newClusterCommand(opts).Commands() {
		if c.Name() == "read-pool" {
			found = true
		}
	}
	if !found {
		t.Error("`adbo cluster` does not register read-pool")
	}
}

func TestReadPoolSubcommandsAreAllRegistered(t *testing.T) {
	opts, _ := readPoolFakes(t)

	have := map[string]bool{}
	for _, c := range newClusterReadPoolCommand(opts).Commands() {
		have[c.Name()] = true
	}
	for _, want := range []string{"create", "list", "scale", "delete"} {
		if !have[want] {
			t.Errorf("read-pool is missing the %q subcommand", want)
		}
	}
}

func TestReadPoolInheritsFractionalCPUWithoutTruncating(t *testing.T) {
	// The API server can hand a quantity back as a bare number. Truncating a
	// fractional core would turn 0.5 into "0", which parses fine as a quantity
	// and so would be copied onto the pool with nobody the wiser.
	db := testDBCluster("my-db", clusterReadyPhase)
	_ = unstructured.SetNestedMap(db.Object, map[string]any{
		"cpu":    float64(0.5),
		"memory": "4Gi",
		"disks":  []any{map[string]any{"name": defaultDataDiskName, "size": "20Gi"}},
	}, "spec", "primarySpec", "resources")

	res, err := readPoolResources(db, readPoolFlags{memory: "8Gi"})
	if err != nil {
		t.Fatalf("readPoolResources: %v", err)
	}
	if cpu, _ := res["cpu"].(string); cpu != "0.5" {
		t.Errorf("cpu = %q, want the primary's 0.5 carried over intact", cpu)
	}
}

func TestQuantityFieldRendersTheFormsTheAPIServerReturns(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   any
		want string
	}{
		{"string", "16Gi", "16Gi"},
		{"milli-string", "500m", "500m"},
		{"whole int", int64(4), "4"},
		{"whole float", float64(2), "2"},
		{"fractional float", float64(1.5), "1.5"},
		{"unset", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := quantityField(tc.in); got != tc.want {
				t.Errorf("quantityField(%v) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// readPoolFakesWithPods is readPoolFakes plus a typed client, so the wait can
// look at the pool's pods. readPoolFakes leaves Typed nil on purpose: most of
// these tests never reach the pods.
func readPoolFakesWithPods(t *testing.T, pods []runtime.Object, objs ...runtime.Object) (*GlobalOptions, *dynamicfake.FakeDynamicClient) {
	t.Helper()
	opts, dyn := readPoolFakes(t, objs...)
	typed := typedfake.NewSimpleClientset(pods...)
	opts.NewClients = func() (*k8s.Clients, error) {
		return &k8s.Clients{Dynamic: dyn, Typed: typed, Namespace: testNamespace, Context: testContext}, nil
	}
	return opts, dyn
}

// poolPod builds a pod the operator would create for a read pool. A pool pod is
// named after the pool; the primary's is not.
func poolPod(name string, cluster string, phase corev1.PodPhase) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
			Labels:    map[string]string{dbClusterPodLabel: cluster},
		},
		Status: corev1.PodStatus{Phase: phase},
	}
}

func unschedulable(pod *corev1.Pod, message string) *corev1.Pod {
	pod.Status.Conditions = append(pod.Status.Conditions, corev1.PodCondition{
		Type:    corev1.PodScheduled,
		Status:  corev1.ConditionFalse,
		Message: message,
	})
	return pod
}

// A pool that cannot be placed used to sit until --timeout and then report only
// the operator's "0/N DBNodes are ready", which says nothing about why.
func TestReadPoolWaitNamesAnUnschedulablePodInsteadOfWaitingOut(t *testing.T) {
	pod := unschedulable(poolPod("al-40cb-reads-1-nm-0", "my-db", corev1.PodPending),
		"0/1 nodes are available: 1 Insufficient cpu.")
	opts, dyn := readPoolFakesWithPods(t, []runtime.Object{pod}, sizedCluster("my-db"))
	shortReadPoolPolling(t)
	dyn.PrependReactor("get", "dbinstances", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, readPoolObj("reads-1", "my-db", 2, "False", "False"), nil
	})

	out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts), "create", "reads-1", "--dbcluster", "my-db")
	if err == nil {
		t.Fatalf("create succeeded, want a failure naming the pod (%s)", out)
	}
	for _, want := range []string{"al-40cb-reads-1-nm-0", "Insufficient cpu", "--nodes"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to mention %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "--timeout ran out") {
		t.Errorf("error = %q, want the pod reason instead of a bare timeout", err)
	}
}

// An OOM-killed pool node is placed, so a scheduling-only check misses it. The
// operator's own criticalIncidents have been seen calling it unschedulable.
func TestReadPoolWaitNamesAnOOMKilledPod(t *testing.T) {
	pod := poolPod("al-40cb-reads-1-0", "my-db", corev1.PodRunning)
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: "database",
		LastTerminationState: corev1.ContainerState{
			Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled"},
		},
	}}
	opts, dyn := readPoolFakesWithPods(t, []runtime.Object{pod}, sizedCluster("my-db"))
	shortReadPoolPolling(t)
	dyn.PrependReactor("get", "dbinstances", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, readPoolObj("reads-1", "my-db", 2, "False", "False"), nil
	})

	_, err := runCRUDCmd(t, newClusterReadPoolCommand(opts), "create", "reads-1", "--dbcluster", "my-db")
	if err == nil {
		t.Fatal("create succeeded, want a failure naming the OOM kill")
	}
	if !strings.Contains(err.Error(), "OOMKilled") || !strings.Contains(err.Error(), "memory") {
		t.Errorf("error = %q, want it to name the OOM kill and point at memory", err)
	}
}

// Ordinary startup must not be reported as a pool that cannot start.
func TestReadPoolWaitLetsNormalStartupProceed(t *testing.T) {
	pod := poolPod("al-40cb-reads-1-0", "my-db", corev1.PodPending)
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name:  "database",
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
	}}
	opts, dyn := readPoolFakesWithPods(t, []runtime.Object{pod}, sizedCluster("my-db"))
	shortReadPoolPolling(t)

	var gets int64
	dyn.PrependReactor("get", "dbinstances", func(k8stesting.Action) (bool, runtime.Object, error) {
		if atomic.AddInt64(&gets, 1) < 5 {
			return true, readPoolObj("reads-1", "my-db", 2, "False", "False"), nil
		}
		return true, readPoolObj("reads-1", "my-db", 2, "True", "True"), nil
	})

	out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts), "create", "reads-1", "--dbcluster", "my-db")
	if err != nil {
		t.Fatalf("create: %v (%s)", err, out)
	}
}

// The primary's pods carry the same dbcluster label as the pool's. Blaming the
// pool for the primary's trouble would send the reader to the wrong place.
func TestReadPoolWaitIgnoresThePrimarysOwnPods(t *testing.T) {
	primary := unschedulable(poolPod("al-2e07-my-db-0", "my-db", corev1.PodPending),
		"0/1 nodes are available: 1 Insufficient cpu.")
	opts, dyn := readPoolFakesWithPods(t, []runtime.Object{primary}, sizedCluster("my-db"))
	shortReadPoolPolling(t)

	var gets int64
	dyn.PrependReactor("get", "dbinstances", func(k8stesting.Action) (bool, runtime.Object, error) {
		if atomic.AddInt64(&gets, 1) < 5 {
			return true, readPoolObj("reads-1", "my-db", 2, "False", "False"), nil
		}
		return true, readPoolObj("reads-1", "my-db", 2, "True", "True"), nil
	})

	out, err := runCRUDCmd(t, newClusterReadPoolCommand(opts), "create", "reads-1", "--dbcluster", "my-db")
	if err != nil {
		t.Fatalf("create failed on the primary's pod: %v (%s)", err, out)
	}
}

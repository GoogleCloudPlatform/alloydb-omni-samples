package cmd

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GoogleCloudPlatform/alloydb-omni-samples/operator-client/internal/k8s"
	"github.com/GoogleCloudPlatform/alloydb-omni-samples/operator-client/internal/output"
)

const (
	// readPoolInstanceType is the only value the DBInstance CRD accepts for
	// spec.instanceType.
	readPoolInstanceType = "ReadPool"

	// defaultReadPoolNodes is what `read-pool create` asks for when --nodes is
	// not given. The CRD's own default is 1, but a pool of one has no more
	// read capacity than a standby read replica, so the useful default is two.
	defaultReadPoolNodes = 2

	// maxReadPoolNodes is the CRD's maximum for spec.nodeCount. Zero is
	// allowed too: it parks a pool without deleting its storage.
	maxReadPoolNodes = 20

	// The conditions a read pool has to reach. Available means the nodes are
	// up; Streaming means they are replaying from the primary, which is what
	// makes their reads current enough to serve.
	availableConditionType = "Available"
	streamingConditionType = "Streaming"

	// readOnlyEndpointName is the entry in status.endpoints that clients use
	// to reach the pool.
	readOnlyEndpointName = "Read-Only"
)

// readPoolPollInterval is how often a wait re-reads the DBInstance.
// A variable so tests do not sleep.
var readPoolPollInterval = 5 * time.Second

func newClusterReadPoolCommand(opts *GlobalOptions) *cobra.Command {
	c := &cobra.Command{
		Use:     "read-pool",
		Aliases: []string{"readpool"},
		Short:   "Manage the read pools of a database cluster",
		Long: "A read pool is a group of read-only nodes that replay from the cluster's\n" +
			"primary, for spreading read traffic without touching the primary's own\n" +
			"capacity. Each pool is a DBInstance owned by the cluster.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	c.AddCommand(
		newReadPoolCreateCommand(opts),
		newReadPoolListCommand(opts),
		newReadPoolScaleCommand(opts),
		newReadPoolDeleteCommand(opts),
	)
	return c
}

// readPoolFlags are the sizing flags shared by create and scale. Leaving them
// all unset is what keeps a pool on the primary's own sizing.
type readPoolFlags struct {
	dbcluster string
	nodes     int
	cpu       string
	memory    string
	disk      string
}

// sized reports whether the caller asked for sizing of their own. When false,
// create leaves spec.resources out entirely and the operator copies the
// primary's resources instead.
func (f readPoolFlags) sized() bool {
	return f.cpu != "" || f.memory != "" || f.disk != ""
}

func newReadPoolCreateCommand(opts *GlobalOptions) *cobra.Command {
	var f readPoolFlags
	var wait *WaitFlags

	cmd := &cobra.Command{
		Use:   "create POOL_NAME",
		Short: "Create a read pool on a database cluster",
		Long: "Create a read pool of --nodes read-only nodes on a cluster.\n\n" +
			"Without --cpu, --memory or --disk the pool inherits the primary's sizing,\n" +
			"which is what keeps it in step when the primary is later scaled. Passing any\n" +
			"one of them pins the whole resources block, filling the rest in from the\n" +
			"primary as it is now.",
		Example: "  adbo cluster read-pool create reads-1\n" +
			"  adbo cluster read-pool create reads-1 --nodes 4\n" +
			"  adbo cluster read-pool create reads-1 --dbcluster my-db --cpu 2 --memory 16Gi",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runReadPoolCreate(cmd, opts, args[0], f, wait.Enabled())
		},
	}
	addReadPoolClusterFlag(cmd, &f)
	cmd.Flags().IntVar(&f.nodes, "nodes", defaultReadPoolNodes,
		fmt.Sprintf("read-only nodes in the pool (0-%d)", maxReadPoolNodes))
	cmd.Flags().StringVar(&f.cpu, "cpu", "", "CPU cores per node, e.g. 2 or 500m (default: the primary's)")
	cmd.Flags().StringVar(&f.memory, "memory", "", "memory per node, e.g. 16Gi (default: the primary's)")
	cmd.Flags().StringVar(&f.disk, "disk", "", "data disk size per node, e.g. 50Gi (default: the primary's)")
	wait = opts.AddWaitFlags(cmd)
	return cmd
}

func newReadPoolListCommand(opts *GlobalOptions) *cobra.Command {
	var f readPoolFlags

	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the read pools of a database cluster",
		Example: "  adbo cluster read-pool list\n  adbo cluster read-pool list --dbcluster my-db",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runReadPoolList(cmd, opts, f)
		},
	}
	addReadPoolClusterFlag(cmd, &f)
	return cmd
}

func newReadPoolScaleCommand(opts *GlobalOptions) *cobra.Command {
	var f readPoolFlags
	var wait *WaitFlags

	cmd := &cobra.Command{
		Use:   "scale POOL_NAME",
		Short: "Change the number of nodes in a read pool",
		Long: "Change a pool's node count. Scaling down removes nodes, so connections\n" +
			"served by them are dropped; the pool itself stays, and --nodes 0 parks it\n" +
			"without giving up its storage.",
		Example: "  adbo cluster read-pool scale reads-1 --nodes 4",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("nodes") {
				return errors.New("--nodes is required: it is the only thing scale changes")
			}
			return runReadPoolScale(cmd, opts, args[0], f, wait.Enabled())
		},
	}
	addReadPoolClusterFlag(cmd, &f)
	cmd.Flags().IntVar(&f.nodes, "nodes", defaultReadPoolNodes,
		fmt.Sprintf("read-only nodes in the pool (0-%d)", maxReadPoolNodes))
	wait = opts.AddWaitFlags(cmd)
	return cmd
}

func newReadPoolDeleteCommand(opts *GlobalOptions) *cobra.Command {
	var f readPoolFlags
	var wait *WaitFlags

	cmd := &cobra.Command{
		Use:     "delete POOL_NAME",
		Aliases: []string{"rm"},
		Short:   "Delete a read pool",
		Long: "Delete a read pool and its nodes. The cluster and its primary are not\n" +
			"touched, and reads sent to the pool's endpoint stop being served.",
		Example: "  adbo cluster read-pool delete reads-1\n  adbo cluster read-pool delete reads-1 -y",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runReadPoolDelete(cmd, opts, args[0], f, wait.Enabled())
		},
	}
	addReadPoolClusterFlag(cmd, &f)
	wait = opts.AddWaitFlags(cmd)
	return cmd
}

func addReadPoolClusterFlag(cmd *cobra.Command, f *readPoolFlags) {
	cmd.Flags().StringVar(&f.dbcluster, "dbcluster", "",
		"the cluster that owns the pool (default: the selected cluster)")
}

// readPoolCluster resolves which cluster a pool belongs to. --dbcluster wins,
// and without it the pool goes on whatever `adbo cluster select` chose, so the
// subcommands behave like every other verb that takes an optional cluster.
func readPoolCluster(opts *GlobalOptions, f readPoolFlags) (string, error) {
	if f.dbcluster != "" {
		return f.dbcluster, nil
	}
	return opts.ClusterName(nil)
}

func runReadPoolCreate(cmd *cobra.Command, opts *GlobalOptions, pool string, f readPoolFlags, wait bool) error {
	if err := validateReadPoolNodes(f.nodes); err != nil {
		return err
	}
	c, err := opts.Clients()
	if err != nil {
		return err
	}
	clusterName, err := readPoolCluster(opts, f)
	if err != nil {
		return err
	}
	out := opts.Prose(cmd)

	ctx, cancel := opts.WithTimeout(cmd.Context())
	defer cancel()

	// Read the parent first: it is where inherited sizing comes from, and a
	// pool on a cluster that does not exist is a typo worth catching before
	// the API server answers with a less specific message.
	db, err := c.In(k8s.DBClusterGVR).Get(ctx, clusterName, metav1.GetOptions{})
	if err != nil {
		if k8s.IsObjectNotFound(err) {
			return fmt.Errorf("cluster %q not found%s; use -n to look in another namespace", clusterName, c.Where())
		}
		return c.FormatErr(err)
	}

	resources, err := readPoolResources(db, f)
	if err != nil {
		return err
	}
	obj := newReadPoolObject(pool, c.Namespace, clusterName, f.nodes, resources)
	if _, err := c.In(k8s.DBInstanceGVR).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("read pool %q already exists%s; scale it with: adbo cluster read-pool scale %s --nodes N",
				pool, c.Where(), pool)
		}
		return c.FormatErr(err)
	}

	sizing := "the primary's sizing"
	if resources != nil {
		sizing = describeReadPoolResources(resources)
	}
	fmt.Fprintf(out, "Created read pool %q on cluster %q (%d %s, %s).\n",
		pool, clusterName, f.nodes, nodeNoun(f.nodes), sizing)

	if wait {
		if err := waitForReadPool(ctx, cmd, opts, c, pool, clusterName); err != nil {
			return err
		}
	}
	return reportReadPool(cmd, opts, c, pool, clusterName, f.nodes, wait)
}

func runReadPoolList(cmd *cobra.Command, opts *GlobalOptions, f readPoolFlags) error {
	c, err := opts.Clients()
	if err != nil {
		return err
	}
	clusterName, err := readPoolCluster(opts, f)
	if err != nil {
		return err
	}

	ctx, cancel := opts.WithTimeout(cmd.Context())
	defer cancel()

	pools, err := listReadPools(ctx, c, clusterName)
	if err != nil {
		return err
	}
	table := output.Table{Headers: []string{"NAME", "NODES", "ENDPOINT", "AVAILABLE", "STREAMING"}}
	for _, p := range pools {
		table.Rows = append(table.Rows, []string{
			p.Name,
			strconv.FormatInt(p.Nodes, 10),
			orDash(p.Endpoint),
			orDash(p.Available),
			orDash(p.Streaming),
		})
	}
	return output.Print(cmd.OutOrStdout(), opts.Output, table, pools)
}

func runReadPoolScale(cmd *cobra.Command, opts *GlobalOptions, pool string, f readPoolFlags, wait bool) error {
	if err := validateReadPoolNodes(f.nodes); err != nil {
		return err
	}
	c, err := opts.Clients()
	if err != nil {
		return err
	}
	clusterName, err := readPoolCluster(opts, f)
	if err != nil {
		return err
	}
	out := opts.Prose(cmd)

	ctx, cancel := opts.WithTimeout(cmd.Context())
	defer cancel()

	obj, err := getReadPool(ctx, c, pool, clusterName)
	if err != nil {
		return err
	}
	from, _, _ := unstructured.NestedInt64(obj.Object, "spec", "nodeCount")
	if from == int64(f.nodes) {
		fmt.Fprintf(out, "Read pool %q already has %d %s; nothing to do.\n", pool, f.nodes, nodeNoun(f.nodes))
		return reportReadPool(cmd, opts, c, pool, clusterName, f.nodes, false)
	}

	// Shrinking drops whatever sessions those nodes were serving, which is not
	// something to do to someone's traffic without asking.
	if int64(f.nodes) < from {
		ok, err := opts.Confirm(cmd, fmt.Sprintf(
			"Scale read pool %q from %d to %d %s? Connections served by the removed nodes are dropped.",
			pool, from, f.nodes, nodeNoun(f.nodes)))
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w; the pool is unchanged", errDeclined)
		}
	}

	body := []byte(fmt.Sprintf(`{"spec":{"nodeCount":%d}}`, f.nodes))
	if _, err := c.In(k8s.DBInstanceGVR).Patch(ctx, pool, types.MergePatchType, body, metav1.PatchOptions{}); err != nil {
		return c.FormatErr(err)
	}
	fmt.Fprintf(out, "Scaling read pool %q from %d to %d %s.\n", pool, from, f.nodes, nodeNoun(f.nodes))

	if wait {
		if err := waitForReadPool(ctx, cmd, opts, c, pool, clusterName); err != nil {
			return err
		}
	}
	return reportReadPool(cmd, opts, c, pool, clusterName, f.nodes, wait)
}

func runReadPoolDelete(cmd *cobra.Command, opts *GlobalOptions, pool string, f readPoolFlags, wait bool) error {
	c, err := opts.Clients()
	if err != nil {
		return err
	}
	clusterName, err := readPoolCluster(opts, f)
	if err != nil {
		return err
	}
	out := opts.Prose(cmd)

	ctx, cancel := opts.WithTimeout(cmd.Context())
	defer cancel()

	obj, err := getReadPool(ctx, c, pool, clusterName)
	if err != nil {
		return err
	}
	nodes, _, _ := unstructured.NestedInt64(obj.Object, "spec", "nodeCount")

	ok, err := opts.Confirm(cmd, fmt.Sprintf(
		"Delete read pool %q (%d %s) from cluster %q? Reads sent to its endpoint stop being served; the cluster itself is untouched.",
		pool, nodes, nodeNoun(int(nodes)), clusterName))
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w; nothing was deleted", errDeclined)
	}

	if err := c.In(k8s.DBInstanceGVR).Delete(ctx, pool, metav1.DeleteOptions{}); err != nil {
		return c.FormatErr(err)
	}
	fmt.Fprintf(out, "Deleting read pool %q.\n", pool)

	gone := false
	if wait {
		if gone, err = waitForReadPoolGone(ctx, c, pool); err != nil {
			return err
		}
		fmt.Fprintf(out, "Read pool %q is gone.\n", pool)
	}
	if !opts.Structured() {
		return nil
	}
	return output.Print(cmd.OutOrStdout(), opts.Output, output.Table{}, deletedReadPool{
		Name:      pool,
		Namespace: c.Namespace,
		DBCluster: clusterName,
		Waited:    wait,
		Gone:      gone,
	})
}

// readPoolInfo is one row of `read-pool list`, and the document the other
// subcommands close with under -o json/yaml.
type readPoolInfo struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	DBCluster string `json:"dbcluster"`
	Nodes     int64  `json:"nodes"`
	Endpoint  string `json:"endpoint,omitempty"`
	Available string `json:"available,omitempty"`
	Streaming string `json:"streaming,omitempty"`
}

// deletedReadPool is what delete did, for -o json/yaml.
type deletedReadPool struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	DBCluster string `json:"dbcluster"`
	Waited    bool   `json:"waited"`
	Gone      bool   `json:"gone"`
}

// listReadPools returns the cluster's pools. DBInstance has no field selector
// for its parent, so the filtering is ours to do: instanceType keeps out any
// other instance kind the operator grows later, and dbcParent keeps out the
// pools of other clusters in the same namespace.
func listReadPools(ctx context.Context, c *k8s.Clients, clusterName string) ([]readPoolInfo, error) {
	list, err := c.In(k8s.DBInstanceGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, c.FormatErr(err)
	}
	var pools []readPoolInfo
	for i := range list.Items {
		obj := &list.Items[i]
		if !isReadPoolOf(obj, clusterName) {
			continue
		}
		pools = append(pools, readPoolInfoOf(obj, c.Namespace, clusterName))
	}
	return pools, nil
}

func readPoolInfoOf(obj *unstructured.Unstructured, namespace, clusterName string) readPoolInfo {
	nodes, _, _ := unstructured.NestedInt64(obj.Object, "spec", "nodeCount")
	available, _, _ := instanceCondition(obj, availableConditionType)
	streaming, _, _ := instanceCondition(obj, streamingConditionType)
	return readPoolInfo{
		Name:      obj.GetName(),
		Namespace: namespace,
		DBCluster: clusterName,
		Nodes:     nodes,
		Endpoint:  readPoolEndpoint(obj),
		Available: available,
		Streaming: streaming,
	}
}

func isReadPoolOf(obj *unstructured.Unstructured, clusterName string) bool {
	typ, _, _ := unstructured.NestedString(obj.Object, "spec", "instanceType")
	parent, _, _ := unstructured.NestedString(obj.Object, "spec", "dbcParent", "name")
	return typ == readPoolInstanceType && parent == clusterName
}

// getReadPool reads one pool and refuses to act on a DBInstance that is not a
// read pool of this cluster, so a name that matches another cluster's pool
// cannot be scaled or deleted by accident.
func getReadPool(ctx context.Context, c *k8s.Clients, pool, clusterName string) (*unstructured.Unstructured, error) {
	obj, err := c.In(k8s.DBInstanceGVR).Get(ctx, pool, metav1.GetOptions{})
	if err != nil {
		if k8s.IsObjectNotFound(err) {
			return nil, fmt.Errorf("read pool %q not found%s; list them with: adbo cluster read-pool list", pool, c.Where())
		}
		return nil, c.FormatErr(err)
	}
	if !isReadPoolOf(obj, clusterName) {
		parent, _, _ := unstructured.NestedString(obj.Object, "spec", "dbcParent", "name")
		return nil, fmt.Errorf("%q is not a read pool of cluster %q (its parent is %s); pass --dbcluster to pick the right cluster",
			pool, clusterName, orUnknownParent(parent))
	}
	return obj, nil
}

// newReadPoolObject builds the DBInstance the operator expects. Field layout
// matches samples/v1_dbinstance_readpool.yaml. A nil resources leaves the
// block out, which is what makes the pool inherit the primary's sizing.
func newReadPoolObject(pool, namespace, clusterName string, nodes int, resources map[string]any) *unstructured.Unstructured {
	spec := map[string]any{
		"instanceType": readPoolInstanceType,
		"dbcParent":    map[string]any{"name": clusterName},
		"nodeCount":    int64(nodes),
	}
	if resources != nil {
		spec["resources"] = resources
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": k8s.APIVersion,
		"kind":       "DBInstance",
		"metadata": map[string]any{
			"name":      pool,
			"namespace": namespace,
		},
		"spec": spec,
	}}
}

// readPoolResources returns the resources block to write, or nil to inherit.
//
// The CRD takes the whole block or none of it, so one override cannot be sent
// on its own: the rest is filled in from the primary as it stands now. That
// also means a pool pinned this way does not follow a later `cluster scale`.
func readPoolResources(db *unstructured.Unstructured, f readPoolFlags) (map[string]any, error) {
	if !f.sized() {
		return nil, nil
	}
	primary, _, _ := unstructured.NestedMap(db.Object, "spec", "primarySpec", "resources")

	cpu := f.cpu
	if cpu == "" {
		cpu = quantityField(primary["cpu"])
	}
	if cpu == "" {
		return nil, fmt.Errorf("the primary has no cpu to copy; pass --cpu as well")
	}
	if _, err := resource.ParseQuantity(cpu); err != nil {
		return nil, fmt.Errorf("--cpu %q is not a valid quantity", f.cpu)
	}

	memory := f.memory
	if memory == "" {
		memory = quantityField(primary["memory"])
	}
	if memory == "" {
		return nil, fmt.Errorf("the primary has no memory to copy; pass --memory as well")
	}
	if q, err := resource.ParseQuantity(memory); err != nil || q.Sign() <= 0 {
		return nil, fmt.Errorf("--memory %q is not a valid positive size", f.memory)
	}

	diskSize := f.disk
	if diskSize == "" {
		diskSize = primaryDataDiskSize(primary)
	}
	if diskSize == "" {
		return nil, fmt.Errorf("the primary has no %s to copy; pass --disk as well", defaultDataDiskName)
	}
	if q, err := resource.ParseQuantity(diskSize); err != nil || q.Sign() <= 0 {
		return nil, fmt.Errorf("--disk %q is not a valid positive size", f.disk)
	}

	return map[string]any{
		"cpu":    cpu,
		"memory": memory,
		"disks": []any{
			map[string]any{"name": defaultDataDiskName, "size": diskSize},
		},
	}, nil
}

// primaryDataDiskSize reads the primary's DataDisk. Sibling disks are left
// alone: a pool only needs the one the database files live on.
func primaryDataDiskSize(primary map[string]any) string {
	disks, _ := primary["disks"].([]any)
	for _, it := range disks {
		d, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if name, _ := d["name"].(string); name == defaultDataDiskName {
			return quantityField(d["size"])
		}
	}
	return ""
}

// quantityField renders a CRD quantity, which the API server may hand back as
// a string ("2", "16Gi") or as a bare number for whole CPU counts.
func quantityField(v any) string {
	switch q := v.(type) {
	case string:
		return q
	case int64:
		return strconv.FormatInt(q, 10)
	case float64:
		// Not truncated: a fractional core ("0.5") would become "0", which is
		// a valid quantity and so would be copied to the pool in silence.
		return strconv.FormatFloat(q, 'f', -1, 64)
	default:
		return ""
	}
}

func describeReadPoolResources(resources map[string]any) string {
	cpu, _ := resources["cpu"].(string)
	memory, _ := resources["memory"].(string)
	return fmt.Sprintf("%s CPU, %s memory, %s disk per node", cpu, memory, primaryDataDiskSize(resources))
}

func validateReadPoolNodes(nodes int) error {
	if nodes < 0 || nodes > maxReadPoolNodes {
		return fmt.Errorf("--nodes must be between 0 and %d", maxReadPoolNodes)
	}
	return nil
}

// waitForReadPool blocks until the pool is Available and Streaming.
//
// Available alone is not enough: the nodes answer before they have replayed
// what they missed, and reads served in that window are behind the primary.
func waitForReadPool(ctx context.Context, cmd *cobra.Command, opts *GlobalOptions, c *k8s.Clients, pool, clusterName string) error {
	out, errOut := opts.Prose(cmd), cmd.ErrOrStderr()
	fmt.Fprintf(out, "Waiting for read pool %q to be available and streaming.\n", pool)

	var lastReport string
	var stuck int
	for {
		obj, err := c.In(k8s.DBInstanceGVR).Get(ctx, pool, metav1.GetOptions{})
		switch {
		case err == nil:
			available, _, availableMsg := instanceCondition(obj, availableConditionType)
			streaming, _, streamingMsg := instanceCondition(obj, streamingConditionType)
			if available == "True" && streaming == "True" {
				fmt.Fprintf(out, "Read pool %q is available and streaming.\n", pool)
				return nil
			}
			// One line per distinct state rather than per poll, so a long
			// wait does not bury whatever else the command printed.
			if report := readPoolProgress(available, streaming, availableMsg, streamingMsg); report != lastReport {
				fmt.Fprintf(errOut, "  %s: %s\n", pool, report)
				lastReport = report
			}
			// The operator says "0/N DBNodes are ready" and stops there. The
			// reason is on the pods, and a pool is an easy thing to size wrong,
			// because every node silently costs the primary's resources again
			// plus a node-manager pod. Without this the command sits until
			// --timeout and then says nothing useful.
			switch trouble := readPoolPodTrouble(ctx, c, clusterName, pool); trouble {
			case "":
				stuck = 0
			default:
				stuck++
				if stuck >= unschedulableStrikes {
					return fmt.Errorf("read pool %q cannot start: %s\n"+
						"Each node costs the primary's resources again, plus a node-manager pod. "+
						"Free capacity, or create the pool with fewer --nodes", pool, trouble)
				}
			}
		case apierrors.IsNotFound(err):
			// Deleted from under the wait; there is nothing left to wait for.
			return fmt.Errorf("read pool %q was removed while waiting for it", pool)
		case ctx.Err() == nil:
			// Likely transient: the pool is already created, so a failed read
			// should not turn that into a failed command.
			fmt.Fprintf(errOut, "  %s: could not read the pool, retrying (%v)\n", pool, c.FormatErr(err))
		}

		select {
		case <-ctx.Done():
			// --timeout is the only deadline on this context, so anything
			// else is a Ctrl+C and must not be reported as a timeout.
			if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return ctx.Err()
			}
			msg := fmt.Sprintf("read pool %q was not available and streaming before --timeout ran out", pool)
			if lastReport != "" {
				msg += fmt.Sprintf(" (last: %s)", lastReport)
			}
			if trouble := readPoolPodTrouble(ctx, c, clusterName, pool); trouble != "" {
				msg += fmt.Sprintf("\n%s", trouble)
			}
			return fmt.Errorf("%s\nCheck on it with: adbo cluster read-pool list", msg)
		case <-time.After(readPoolPollInterval):
		}
	}
}

// waitForReadPoolGone waits for the DBInstance to actually disappear, which is
// what tells the caller the nodes are gone rather than still terminating.
func waitForReadPoolGone(ctx context.Context, c *k8s.Clients, pool string) (bool, error) {
	for {
		_, err := c.In(k8s.DBInstanceGVR).Get(ctx, pool, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			return true, nil
		case err != nil && ctx.Err() == nil && !apierrors.IsNotFound(err):
			// Fall through and retry: a read blip should not strand a delete
			// that the API server already accepted.
		}

		select {
		case <-ctx.Done():
			if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return false, ctx.Err()
			}
			return false, fmt.Errorf("read pool %q was still being deleted when --timeout ran out\n"+
				"The operator carries on without adbo; check with: adbo cluster read-pool list", pool)
		case <-time.After(readPoolPollInterval):
		}
	}
}

// readPoolPodTrouble returns why one of the pool's pods cannot run, or "" when
// none of them is complaining. It covers more than scheduling: a pool node that
// is placed and then OOM-killed reports nothing to status.conditions beyond the
// node count, and the operator's own criticalIncidents have been seen calling an
// OOM-killed pod unschedulable.
func readPoolPodTrouble(ctx context.Context, c *k8s.Clients, clusterName, pool string) string {
	if c.Typed == nil {
		return ""
	}
	pods, err := c.Typed.CoreV1().Pods(c.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: dbClusterPodLabel + "=" + clusterName,
	})
	if err != nil {
		return ""
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		// Pool pods are named after the pool; the primary's are not.
		if !strings.Contains(pod.Name, pool) {
			continue
		}
		for _, cond := range pod.Status.Conditions {
			if cond.Type == corev1.PodScheduled && cond.Status == corev1.ConditionFalse && cond.Message != "" {
				return fmt.Sprintf("%s cannot be scheduled: %s", pod.Name, cond.Message)
			}
		}
		for _, cs := range pod.Status.ContainerStatuses {
			if w := cs.State.Waiting; w != nil && isBlockedWaitReason(w.Reason) {
				return fmt.Sprintf("%s container %s is %s", pod.Name, cs.Name, w.Reason)
			}
			if t := cs.LastTerminationState.Terminated; t != nil && t.Reason == "OOMKilled" {
				return fmt.Sprintf("%s container %s was OOMKilled; it needs more memory than the primary's", pod.Name, cs.Name)
			}
		}
	}
	return ""
}

// isBlockedWaitReason marks the waiting reasons a pool does not recover from on
// its own. A plain ContainerCreating or PodInitializing is normal startup.
func isBlockedWaitReason(reason string) bool {
	switch reason {
	case "CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "CreateContainerConfigError", "CreateContainerError":
		return true
	}
	return false
}

func readPoolProgress(available, streaming, availableMsg, streamingMsg string) string {
	switch {
	case available != "True":
		return "not available yet" + parenthesize(firstNonEmpty(availableMsg, available))
	case streaming != "True":
		return "available, not streaming yet" + parenthesize(firstNonEmpty(streamingMsg, streaming))
	default:
		return "available and streaming"
	}
}

// reportReadPool closes a create or scale with the pool's current state under
// -o json/yaml. Prose callers have already had their sentence.
func reportReadPool(cmd *cobra.Command, opts *GlobalOptions, c *k8s.Clients, pool, clusterName string, nodes int, waited bool) error {
	if !opts.Structured() {
		return nil
	}
	info := readPoolInfo{
		Name:      pool,
		Namespace: c.Namespace,
		DBCluster: clusterName,
		Nodes:     int64(nodes),
	}
	// Only a wait can promise the conditions are current; without one, a
	// freshly created pool has no conditions at all yet.
	if waited {
		ctx, cancel := cleanupContext(cmd.Context())
		defer cancel()
		if obj, err := c.In(k8s.DBInstanceGVR).Get(ctx, pool, metav1.GetOptions{}); err == nil {
			info = readPoolInfoOf(obj, c.Namespace, clusterName)
		}
	}
	return output.Print(cmd.OutOrStdout(), opts.Output, output.Table{}, info)
}

// instanceCondition reads one of a DBInstance's conditions. All three results
// are empty when the operator has not posted that condition yet, which is the
// normal state of a pool the operator has only just seen.
func instanceCondition(obj *unstructured.Unstructured, want string) (status, reason, message string) {
	conds, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, it := range conds {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := m["type"].(string); t != want {
			continue
		}
		status, _ = m["status"].(string)
		reason, _ = m["reason"].(string)
		message, _ = m["message"].(string)
		return status, reason, message
	}
	return "", "", ""
}

// readPoolEndpoint returns the pool's Read-Only endpoint, which is the address
// clients point at. Entries carry host:port.
func readPoolEndpoint(obj *unstructured.Unstructured) string {
	endpoints, _, _ := unstructured.NestedSlice(obj.Object, "status", "endpoints")
	for _, it := range endpoints {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if name, _ := m["name"].(string); name != readOnlyEndpointName {
			continue
		}
		value, _ := m["value"].(string)
		return value
	}
	return ""
}

func nodeNoun(nodes int) string {
	if nodes == 1 {
		return "node"
	}
	return "nodes"
}

func orUnknownParent(parent string) string {
	if parent == "" {
		return "not set"
	}
	return strconv.Quote(parent)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func parenthesize(s string) string {
	if s == "" {
		return ""
	}
	return " (" + s + ")"
}

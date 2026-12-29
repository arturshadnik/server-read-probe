// Command server-read-probe measures cluster-wide list and single-object get latency
// through the controller-runtime informer cache, the cache without deep copies, the
// API server directly, and the API server's watch cache (list with resourceVersion 0).
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	goruntime "runtime"
	"slices"
	"strings"
	"time"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

var (
	iterations = flag.Int("iterations", 10, "measured rounds per kind and path")
	interval   = flag.Duration("interval", 5*time.Minute, "time between cycles")
	once       = flag.Bool("once", false, "run one cycle and exit")
)

const durWidth = 10

// kindSpec describes one kind to probe.
type kindSpec struct {
	name    string
	newList func() client.ObjectList
	newObj  func() client.Object
}

var kinds = []kindSpec{
	{name: "secrets", newList: func() client.ObjectList { return &corev1.SecretList{} }, newObj: func() client.Object { return &corev1.Secret{} }},
	{name: "configmaps", newList: func() client.ObjectList { return &corev1.ConfigMapList{} }, newObj: func() client.Object { return &corev1.ConfigMap{} }},
	{name: "deployments", newList: func() client.ObjectList { return &appsv1.DeploymentList{} }, newObj: func() client.Object { return &appsv1.Deployment{} }},
	{name: "services", newList: func() client.ObjectList { return &corev1.ServiceList{} }, newObj: func() client.Object { return &corev1.Service{} }},
	{name: "pods", newList: func() client.ObjectList { return &corev1.PodList{} }, newObj: func() client.Object { return &corev1.Pod{} }},
}

type reader struct {
	name     string
	r        client.Reader
	listOpts []client.ListOption
	getOpts  []client.GetOption
}

// result holds the timings for one kind on one reader.
type result struct {
	items   int
	lists   []time.Duration
	gets    []time.Duration
	listErr error
	getErr  error
}

func main() {
	flag.Parse()
	log.SetFlags(log.LstdFlags | log.LUTC)
	// controller-runtime panics with a stack dump when its internal logger fires
	// without SetLogger having been called; discard its logs.
	ctrl.SetLogger(logr.Discard())
	ctx := ctrl.SetupSignalHandler()

	if !*once && *interval <= 0 {
		log.Fatalf("interval must be positive")
	}

	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))

	cfg, err := ctrl.GetConfig()
	if err != nil {
		log.Fatalf("get kubeconfig: %v", err)
	}

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
	})
	if err != nil {
		log.Fatalf("create manager: %v", err)
	}

	// Force the informers to exist so the manager starts watching all five kinds.
	for _, k := range kinds {
		if _, err := mgr.GetCache().GetInformer(ctx, k.newObj()); err != nil {
			log.Fatalf("create informer for %s: %v", k.name, err)
		}
	}

	go func() {
		if err := mgr.Start(ctx); err != nil {
			log.Fatalf("start manager: %v", err)
		}
	}()

	log.Printf("waiting for informer caches to sync")
	if !mgr.GetCache().WaitForCacheSync(ctx) {
		log.Fatalf("informer caches failed to sync")
	}
	log.Printf("informer caches synced")

	readers := []reader{
		{name: "cache", r: mgr.GetClient()},
		// Same cache reader, but without the per-object deep copy the client does by default.
		{name: "cache-nocopy", r: mgr.GetClient(),
			listOpts: []client.ListOption{client.UnsafeDisableDeepCopy},
			getOpts:  []client.GetOption{client.UnsafeDisableDeepCopy}},
		{name: "apiserver", r: mgr.GetAPIReader()},
		// List with resourceVersion=0 is answered from the API server's watch cache, not etcd.
		{name: "apiserver-rv0", r: mgr.GetAPIReader(),
			listOpts: []client.ListOption{&client.ListOptions{Raw: &metav1.ListOptions{ResourceVersion: "0"}}}},
	}

	ticker := time.NewTicker(*interval)
	defer ticker.Stop()

	for cycle := 1; ; cycle++ {
		probeCycle(ctx, cycle, readers)
		if *once {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func probeCycle(ctx context.Context, cycle int, readers []reader) {
	log.Printf("=== cycle %d (%d measured rounds per kind and path, one warmup round) ===", cycle, *iterations)
	cachedObjects := 0
	for _, k := range kinds {
		results := make(map[string]result, len(readers))
		for _, rd := range readers {
			res := measure(ctx, rd, k)
			results[rd.name] = res
			log.Printf("%-11s %-14s %s", k.name, rd.name, res)
		}
		cached, nocopy := results["cache"], results["cache-nocopy"]
		direct, rv0 := results["apiserver"], results["apiserver-rv0"]
		log.Printf("%-11s %-14s apiserver/cache list=%6s get=%6s  nocopy/cache list=%6s get=%6s  rv0/apiserver list=%6s",
			k.name, "ratios",
			ratio(meanOf(direct.lists), meanOf(cached.lists)),
			ratio(meanOf(direct.gets), meanOf(cached.gets)),
			ratio(meanOf(nocopy.lists), meanOf(cached.lists)),
			ratio(meanOf(nocopy.gets), meanOf(cached.gets)),
			ratio(meanOf(rv0.lists), meanOf(direct.lists)))
		log.Print(strings.Repeat("-", 140))
		cachedObjects += cached.items
	}
	log.Printf("cache path lists %d objects across %d kinds, heap in use %.1f MiB", cachedObjects, len(kinds), heapMiB())
}

// ratio renders a/b, or "n/a" when either side has no samples.
func ratio(a, b time.Duration) string {
	if a <= 0 || b <= 0 {
		return "n/a"
	}
	r := float64(a) / float64(b)
	if r < 1 {
		return fmt.Sprintf("%.2fx", r)
	}
	return fmt.Sprintf("%.1fx", r)
}

func heapMiB() float64 {
	var ms goruntime.MemStats
	goruntime.ReadMemStats(&ms)
	return float64(ms.HeapAlloc) / (1 << 20)
}

// measure runs a cluster-wide list followed by a get of the first listed object,
// iterations times, and records each duration. One extra unrecorded round runs
// first so heap growth and server-side warmup don't skew the first sample.
func measure(ctx context.Context, rd reader, k kindSpec) result {
	var res result
	for i := range *iterations + 1 {
		if ctx.Err() != nil {
			break
		}
		record := i > 0

		list := k.newList()
		start := time.Now()
		err := rd.r.List(ctx, list, rd.listOpts...)
		if record {
			res.lists = append(res.lists, time.Since(start))
		}
		if err != nil {
			if res.listErr == nil {
				res.listErr = err
			}
			continue
		}

		items, err := meta.ExtractList(list)
		if err != nil {
			if res.listErr == nil {
				res.listErr = err
			}
			continue
		}
		res.items = len(items)
		if len(items) == 0 {
			continue
		}

		// The cache returns objects that satisfy client.Object; the type assertion
		// is safe for the built-in kinds listed in kinds.
		first, ok := items[0].(client.Object)
		if !ok {
			if res.getErr == nil {
				res.getErr = fmt.Errorf("listed item %T is not a client.Object", items[0])
			}
			continue
		}

		obj := k.newObj()
		start = time.Now()
		err = rd.r.Get(ctx, client.ObjectKeyFromObject(first), obj, rd.getOpts...)
		if record {
			res.gets = append(res.gets, time.Since(start))
		}
		if err != nil && res.getErr == nil {
			res.getErr = err
		}
	}
	return res
}

func (r result) String() string {
	s := fmt.Sprintf("items=%-6d list[%s] get[%s]", r.items, summarize(r.lists), summarize(r.gets))
	if r.listErr != nil {
		s += fmt.Sprintf(" listErr=%q", r.listErr)
	}
	if r.getErr != nil {
		s += fmt.Sprintf(" getErr=%q", r.getErr)
	}
	return s
}

func summarize(ds []time.Duration) string {
	if len(ds) == 0 {
		return fmt.Sprintf("mean=%*s min=%*s p50=%*s max=%*s",
			durWidth, "n/a", durWidth, "n/a", durWidth, "n/a", durWidth, "n/a")
	}
	sorted := slices.Clone(ds)
	slices.Sort(sorted)
	return fmt.Sprintf("mean=%*s min=%*s p50=%*s max=%*s",
		durWidth, formatDur(meanOf(sorted)),
		durWidth, formatDur(sorted[0]),
		durWidth, formatDur(sorted[len(sorted)/2]),
		durWidth, formatDur(sorted[len(sorted)-1]),
	)
}

func meanOf(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	var sum time.Duration
	for _, d := range ds {
		sum += d
	}
	return sum / time.Duration(len(ds))
}

// formatDur renders milliseconds with two decimals, microseconds as whole numbers,
// and anything under a microsecond in nanoseconds.
func formatDur(d time.Duration) string {
	switch {
	case d >= time.Millisecond:
		return fmt.Sprintf("%.2fms", float64(d)/float64(time.Millisecond))
	case d >= time.Microsecond:
		return fmt.Sprintf("%dµs", d.Round(time.Microsecond)/time.Microsecond)
	default:
		return fmt.Sprintf("%dns", d.Nanoseconds())
	}
}

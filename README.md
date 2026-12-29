# server-read-probe

Measures how much faster Kubernetes reads are through a controller-runtime informer cache than directly against the API server, and how much of each path's time goes to copying, network and storage.

For five kinds (Secrets, ConfigMaps, Deployments, Services, Pods) every cycle, the probe runs a cluster-wide list and then a get of the first listed object, 10 measured times each after one unrecorded warmup round. It repeats on four paths:

| path | what it reads |
| --- | --- |
| `cache` | the manager's cache-backed client, which deep copies every object on read |
| `cache-nocopy` | the same client with the deep copy turned off, showing the copy cost |
| `apiserver` | the API reader, which bypasses the cache and goes to the API server |
| `apiserver-rv0` | a list with `resourceVersion=0`, answered from the API server's watch cache rather than etcd |

Each row logs mean, min, p50 and max for list and get. A `ratios` row follows:

- `apiserver/cache`: API server time divided by cache time. Higher means the cache saves more.
- `nocopy/cache`: time without the deep copy divided by time with it. Below 1.0 means copying costs that fraction of the cache read.
- `rv0/apiserver`: watch-cache list time divided by normal list time. Below 1.0 means the normal list is paying for etcd. Before Kubernetes 1.31, a normal list reads every object from etcd. From 1.31 on, it fetches only the current revision from etcd, waits for the watch cache to catch up, then answers from the cache. That fixed cost dominates small lists, so the ratio sits well below 1.0 on small clusters and approaches 1.0 as lists grow.
- Both faster paths give something up. Without the deep copy, the client hands back the cache's own objects, so any change you make to one also changes the cache. A `resourceVersion=0` list may return data older than what you last read or wrote.

The probe repeats every 5 minutes until it receives SIGINT or SIGTERM, and logs the number of cached objects and the heap in use at the end of each cycle.

## Running in a cluster

To run one cycle, print the results and clean up:

```sh
make docker-build PUSH=true REPOSITORY=your-registry/server-read-probe TAG=dev
make probe REPOSITORY=your-registry/server-read-probe TAG=dev
```

`make probe` installs the chart under a unique release name (`server-read-probe-<unix time>`) as a Job in the current kubeconfig context and namespace. It waits up to `TIMEOUT` (default `10m`) for the Job to finish, runs `ITERATIONS` (default `10`) measured rounds per kind, prints the pod logs, and uninstalls the release. It uninstalls even if the Job fails, times out or you press Ctrl-C, and exits nonzero when the Job did not succeed.

To keep the probe running every cycle as a Deployment:

```sh
helm install probe ./charts/server-read-probe --set image.repository=your-registry/server-read-probe --set image.tag=dev
kubectl logs -f deploy/server-read-probe
```

Set `once=true` on the chart to get a Job that runs one cycle; the chart adds `--once` for you.

The chart creates a ServiceAccount bound to a ClusterRole that allows get, list and watch on the five probed kinds. It does not grant access to other resources or verbs.

## Flags

| flag | default | meaning |
| --- | --- | --- |
| `--iterations` | 10 | measured rounds per kind and path |
| `--interval` | 5m | time between cycles |
| `--once` | false | run one cycle and exit |

The chart passes `--set args[0]=--iterations=20` style values through to the probe.

## Running locally

```sh
make build
./bin/server-read-probe --once
```

Locally it uses the current kubeconfig context.

## Sample output

One cycle from a fresh kind cluster, trimmed to the Secrets rows:

```
2026/12/29 19:13:56 waiting for informer caches to sync
2026/12/29 19:13:56 informer caches synced
2026/12/29 19:13:56 === cycle 1 (10 measured rounds per kind and path, one warmup round) ===
2026/12/29 19:13:56 secrets     cache          items=2      list[mean=       3µs min=       2µs p50=       3µs max=       6µs] get[mean=       2µs min=       2µs p50=       2µs max=       3µs]
2026/12/29 19:13:56 secrets     cache-nocopy   items=2      list[mean=     829ns min=     500ns p50=     625ns max=       2µs] get[mean=     408ns min=     291ns p50=     333ns max=       1µs]
2026/12/29 19:13:56 secrets     apiserver      items=2      list[mean=     659µs min=     508µs p50=     674µs max=     835µs] get[mean=     671µs min=     559µs p50=     676µs max=     817µs]
2026/12/29 19:13:56 secrets     apiserver-rv0  items=2      list[mean=     358µs min=     310µs p50=     353µs max=     425µs] get[mean=     622µs min=     514µs p50=     601µs max=     894µs]
2026/12/29 19:13:56 secrets     ratios         apiserver/cache list=194.1x get=311.0x  nocopy/cache list= 0.24x get= 0.19x  rv0/apiserver list= 0.54x
...
2026/12/29 19:13:56 cache path lists 29 objects across 5 kinds, heap in use 3.8 MiB
```

Timestamps are UTC. A kind with a failed list or get shows `n/a` for that ratio.

## Caveats

The informer cache holds every watched object in memory for the life of the pod, including the full contents of all cluster Secrets and ConfigMaps. That is what lets the probe measure cache reads, and the heap line shows the cost, but memory use grows with the size of the cluster. Treat this as a diagnostic tool, not a long-running service, and delete the release when you are done:

```sh
helm uninstall probe
```

The probe logs only item counts, timings and heap size, never object contents.

## Development

```sh
make reviewable   # go fmt, go vet, go test, go mod tidy
make test
```

## License

Apache-2.0. See [LICENSE](LICENSE).

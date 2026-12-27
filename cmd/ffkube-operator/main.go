// ffkube-operator watches media folders and converts files in Kubernetes Jobs.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/controller"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	o := controller.Options{
		// Only for the progress. All pods are asked one after the other, so a network
		// that lets nothing through must not take long.
		HTTP: &http.Client{Timeout: time.Second},
		// Almost nothing, so that any node can start a conversion. Without a
		// limit it still uses all idle cores, and gives way to other pods.
		CPURequest:    resource.MustParse("100m"),
		MemoryRequest: resource.MustParse("2Gi"),
		MemoryLimit:   resource.MustParse("8Gi"),
	}
	var retries, perNode int
	var nodes, moreClaims, metricsAddr, probeAddr string
	flag.StringVar(&o.Namespace, "namespace", os.Getenv("POD_NAMESPACE"), "namespace to work in")
	flag.StringVar(&o.MediaRoot, "media-root", "/media", "where the media share is mounted in this pod")
	flag.StringVar(&o.MediaClaim, "media-claim", "media", "PersistentVolumeClaim of the media share")
	flag.StringVar(&moreClaims, "more-claims", "", "further PersistentVolumeClaims that libraries can name, separated by commas; this pod must mount each at --claims-root/NAME")
	flag.StringVar(&o.ClaimsRoot, "claims-root", "/claims", "folder with the mounts of --more-claims")
	flag.StringVar(&o.Image, "converter-image", "", "image for conversion jobs (default: the one that belongs to this pod's image)")
	flag.StringVar(&nodes, "nodes", "", "names of the nodes that convert, separated by commas (default: every node that accepts normal pods)")
	flag.IntVar(&perNode, "per-node", 1, "conversions that a node runs at the same time, unless it has the label ffkube.io/max-conversions")
	flag.Var(quantity{&o.CPURequest}, "cpu", "CPU reserved for a conversion; it always uses idle cores beyond that")
	flag.Var(quantity{&o.MemoryRequest}, "memory", "memory request of a conversion")
	flag.Var(quantity{&o.MemoryLimit}, "memory-limit", "memory limit of a conversion")
	flag.StringVar(&o.PriorityClass, "priority-class", "", "PriorityClass of conversions")
	flag.Int64Var(&o.RunAsUser, "run-as-user", 1000, "user ID of conversions; needs write access to the share")
	flag.Int64Var(&o.RunAsGroup, "run-as-group", 1000, "group ID of conversions")
	flag.BoolVar(&o.AllowArgs, "allow-args", false, "let FFmpegJobs run ffmpeg with any arguments, without access to the network")
	flag.IntVar(&retries, "retries", 2, "retries after failures that may be temporary")
	flag.DurationVar(&o.JobDeadline, "job-deadline", 48*time.Hour, "longest time for one file, including retries")
	flag.DurationVar(&o.KeepSucceeded, "keep-succeeded", 7*24*time.Hour, "how long finished Transcodes stay visible")
	flag.DurationVar(&o.PollInterval, "poll-interval", 30*time.Second, "how often to read progress")
	flag.StringVar(&metricsAddr, "metrics-addr", ":8080", "address for metrics")
	flag.StringVar(&probeAddr, "probe-addr", ":8081", "address for health checks")
	flag.Parse()

	o.Retries, o.PerNode = int32(retries), int32(perNode)
	o.Nodes, o.MoreClaims = names(nodes), names(moreClaims)
	switch {
	case o.Namespace == "":
		return fmt.Errorf("--namespace is required")
	case perNode < 1 || perNode > 100:
		return fmt.Errorf("--per-node must be between 1 and 100")
	case retries < 0 || o.PollInterval <= 0 || o.JobDeadline < time.Second:
		return fmt.Errorf("--retries, --poll-interval and --job-deadline must be positive")
	}

	ctrl.SetLogger(zap.New())
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return err
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		return err
	}
	cfg, err := ctrl.GetConfig()
	if err != nil {
		return err
	}
	if o.Image == "" {
		if o.Image, o.PullSecrets, err = matchingConverter(cfg, scheme, o.Namespace, os.Getenv("POD_NAME")); err != nil {
			return fmt.Errorf("find the converter image, or set --converter-image: %w", err)
		}
	}
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                  scheme,
		Cache:                   controller.CacheOptions(o.Namespace),
		Metrics:                 metricsserver.Options{BindAddress: metricsAddr},
		HealthProbeBindAddress:  probeAddr,
		LeaderElection:          true,
		LeaderElectionID:        "ffkube",
		LeaderElectionNamespace: o.Namespace,
		// The defaults end the operator after 10 seconds without the API server,
		// which a busy home cluster exceeds. The price is up to a minute
		// until a new pod takes over after a crash.
		LeaseDuration: new(60 * time.Second),
		RenewDeadline: new(45 * time.Second),
		RetryPeriod:   new(5 * time.Second),
		// A normal stop gives the lock back, so that updates need not wait.
		// This is safe because the program ends right after Start.
		LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		return err
	}
	if err := controller.Setup(mgr, &o); err != nil {
		return err
	}
	if err := mgr.AddHealthzCheck("ping", healthz.Ping); err != nil {
		return err
	}
	return mgr.Start(ctrl.SetupSignalHandler())
}

func names(list string) []string {
	var out []string
	for name := range strings.SplitSeq(list, ",") {
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// matchingConverter finds the converter image that belongs to this operator:
// same registry and version, "converter" instead of "operator". So a deployment
// tool has to change only the image of the Deployment.
func matchingConverter(cfg *rest.Config, scheme *runtime.Scheme, namespace, name string) (string, []corev1.LocalObjectReference, error) {
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return "", nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var pod corev1.Pod
	if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &pod); err != nil {
		return "", nil, err
	}
	for _, ct := range pod.Spec.Containers {
		if ct.Name == "operator" {
			image, err := controller.ConverterImage(ct.Image)
			return image, pod.Spec.ImagePullSecrets, err
		}
	}
	return "", nil, fmt.Errorf("pod %s has no container named operator", name)
}

type quantity struct{ *resource.Quantity }

func (q quantity) Set(s string) error {
	v, err := resource.ParseQuantity(s)
	if err == nil {
		*q.Quantity = v
	}
	return err
}

func (q quantity) String() string {
	if q.Quantity == nil {
		return ""
	}
	return q.Quantity.String()
}

package container

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	// OHLCProviderEnv is the backtest price source for a worker pod.
	// Unset means yahoo. An empty value is not written.
	OHLCProviderEnv = "OHLC_PROVIDER"
)

// saNamespaceFile is the ServiceAccount volume's namespace file.
// Tests point it at a fixture; the process reads the in-cluster path.
var saNamespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"

type ohlcProviderContextKey struct{}

// WithOHLCProvider stores the backtest price source on ctx for Engine.Start.
// An empty provider leaves OHLC_PROVIDER unset on the pod.
func WithOHLCProvider(ctx context.Context, provider string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ohlcProviderContextKey{}, strings.TrimSpace(provider))
}

func ohlcProviderFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	provider, _ := ctx.Value(ohlcProviderContextKey{}).(string)
	return strings.TrimSpace(provider)
}

var dns1123Label = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// A Kubernetes engine can list the service pods it started.
var _ ServicePodPresence = (*engine)(nil)

type engine struct {
	client         kubernetes.Interface
	namespace      string
	resources      corev1.ResourceRequirements
	serviceAccount string
	ownerName      string
	ownerUID       types.UID
	// startMu keeps a count and the create that follows it one step, so two
	// starts in this process cannot both pass the cap.
	startMu sync.Mutex
}

type container struct {
	client    kubernetes.Interface
	namespace string
	name      string
}

// NewEngine builds a Kubernetes engine. In-cluster it uses rest.InClusterConfig
// and the ServiceAccount namespace. Out-of-cluster it loads kubeconfig from
// KUBECONFIG or the default cluster config path (~/.kube/config).
// POD_NAMESPACE or KUBERNETES_NAMESPACE selects the namespace when set.
// A missing namespace or a missing in-cluster serviceaccount volume stops NewEngine.
func NewEngine() (Engine, error) {
	// A bad quantity or half an owner fails here, before the client is built,
	// so startup names the setting even when kubeconfig is also missing.
	if _, err := servicePodSettingsFromEnv(); err != nil {
		return nil, err
	}

	cfg, ns, err := restConfig()
	if err != nil {
		return nil, err
	}

	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("error creating kubernetes client: %w", err)
	}

	return NewEngineWithClient(client, ns)
}

// NewEngineWithClient is used by tests (fake clientset) and by NewEngine.
// An empty namespace is an error.
func NewEngineWithClient(client kubernetes.Interface, namespace string) (Engine, error) {
	namespace = strings.TrimSpace(namespace)
	if namespace == "" {
		return nil, fmt.Errorf("kubernetes namespace is missing")
	}

	settings, err := servicePodSettingsFromEnv()
	if err != nil {
		return nil, err
	}

	return &engine{
		client:         client,
		namespace:      namespace,
		resources:      settings.resources,
		serviceAccount: settings.serviceAccount,
		ownerName:      settings.ownerName,
		ownerUID:       settings.ownerUID,
	}, nil
}

func restConfig() (*rest.Config, string, error) {
	cfg, err := loadRESTConfig()
	if err != nil {
		return nil, "", err
	}

	if ns, ok := explicitNamespace(); ok {
		return cfg, ns, nil
	}

	if inClusterEnv() {
		ns, err := inClusterNamespace()
		if err != nil {
			return nil, "", err
		}

		return cfg, ns, nil
	}

	ns, err := kubeconfigNamespace(kubeconfigLoader())
	if err != nil {
		return nil, "", err
	}

	return cfg, ns, nil
}

func loadRESTConfig() (*rest.Config, error) {
	if inClusterEnv() {
		return inClusterRESTConfig()
	}

	cfg, err := kubeconfigLoader().ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("error loading kubernetes config: %w", err)
	}

	return cfg, nil
}

// inClusterEnv matches rest.InClusterConfig: both service env vars must be set.
func inClusterEnv() bool {
	return os.Getenv("KUBERNETES_SERVICE_HOST") != "" && os.Getenv("KUBERNETES_SERVICE_PORT") != ""
}

// loadInClusterConfig reads the in-cluster REST config. Tests replace it.
// Production calls rest.InClusterConfig, which reads the serviceaccount token.
var loadInClusterConfig = rest.InClusterConfig

// inClusterRESTConfig refuses to continue when the serviceaccount volume is
// not mounted. rest.InClusterConfig's error is the missing token file, and a
// kubeconfig on the side is not a substitute.
func inClusterRESTConfig() (*rest.Config, error) {
	cfg, err := loadInClusterConfig()
	if err == nil {
		return cfg, nil
	}

	if os.IsNotExist(err) {
		return nil, fmt.Errorf("kubernetes serviceaccount volume is missing: %w", err)
	}

	return nil, fmt.Errorf("in-cluster kubernetes config: %w", err)
}

func kubeconfigLoader() clientcmd.ClientConfig {
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(),
		&clientcmd.ConfigOverrides{},
	)
}

func explicitNamespace() (string, bool) {
	for _, key := range []string{"POD_NAMESPACE", "KUBERNETES_NAMESPACE"} {
		if ns := strings.TrimSpace(os.Getenv(key)); ns != "" {
			return ns, true
		}
	}

	return "", false
}

func kubeconfigNamespace(loader clientcmd.ClientConfig) (string, error) {
	// Namespace reports "default" when the context namespace is empty.
	// The raw context field is the configured namespace.
	if _, _, err := loader.Namespace(); err != nil {
		return "", fmt.Errorf("kubernetes namespace: %w", err)
	}

	raw, err := loader.RawConfig()
	if err != nil {
		return "", fmt.Errorf("kubernetes namespace: %w", err)
	}

	ctx := raw.Contexts[raw.CurrentContext]
	if ctx == nil || strings.TrimSpace(ctx.Namespace) == "" {
		return "", fmt.Errorf("kubernetes namespace is missing: kubeconfig context %q has no namespace", raw.CurrentContext)
	}

	return strings.TrimSpace(ctx.Namespace), nil
}

func inClusterNamespace() (string, error) {
	data, err := os.ReadFile(saNamespaceFile)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("kubernetes namespace is missing: %w", err)
		}

		return "", fmt.Errorf("kubernetes namespace: %w", err)
	}

	ns := strings.TrimSpace(string(data))
	if ns == "" {
		return "", fmt.Errorf("kubernetes namespace is missing: %s is empty", saNamespaceFile)
	}

	return ns, nil
}

func workerLabels(name string) map[string]string {
	return map[string]string{
		LabelPlatform: LabelPlatformValue,
		LabelType:     LabelTypeService,
		LabelAppName:  name,
	}
}

func serviceEnv(ohlcProvider string) []corev1.EnvVar {
	// No database URL, no storage endpoint, and no object-store keys.
	// Bars arrive on the worker request. The worker does not read
	// STORAGE_ENDPOINT. The Zipline deployment sets that for ingest.
	env := []corev1.EnvVar{
		{Name: "BROKER_HOSTNAME", Value: environment.GetServerAddress()},
		{Name: "BROKER_PORT", Value: environment.GetGRPCPort()},
		{Name: "LOGLEVEL", Value: environment.GetLogLevel()},
	}
	if provider := strings.TrimSpace(ohlcProvider); provider != "" {
		env = append(env, corev1.EnvVar{Name: OHLCProviderEnv, Value: provider})
	}
	return env
}

func (e *engine) wrap(pod *corev1.Pod) Container {
	return &container{
		client:    e.client,
		namespace: e.namespace,
		name:      pod.Name,
	}
}

func (e *engine) Get(ctx context.Context, name string) (Container, error) {
	if name == "" {
		return nil, fmt.Errorf("workload name is empty")
	}

	pods := e.client.CoreV1().Pods(e.namespace)

	pod, err := pods.Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		return e.wrap(pod), nil
	}

	if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("error getting pod %s: %w", name, err)
	}

	list, err := pods.List(ctx, metav1.ListOptions{
		LabelSelector: labels.Set{LabelAppName: name}.String(),
	})
	if err != nil {
		return nil, fmt.Errorf("error listing pods for %s: %w", name, err)
	}

	if len(list.Items) == 0 {
		return nil, fmt.Errorf("workload %q not found in namespace %s", name, e.namespace)
	}

	return e.wrap(pickPod(list.Items)), nil
}

// serviceRunAsUser is the uid of the foreverbull account in the Zipline
// image. The image names that account instead of writing a numeric USER.
// Setting the uid here is what lets runAsNonRoot verify the process.
const serviceRunAsUser int64 = 10001

func servicePodSecurity() *corev1.PodSecurityContext {
	nonRoot := true
	uid := serviceRunAsUser
	return &corev1.PodSecurityContext{
		RunAsNonRoot:   &nonRoot,
		RunAsUser:      &uid,
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
}

func serviceContainerSecurity() *corev1.SecurityContext {
	nonRoot := true
	uid := serviceRunAsUser
	escalate := false
	return &corev1.SecurityContext{
		RunAsNonRoot:             &nonRoot,
		RunAsUser:                &uid,
		AllowPrivilegeEscalation: &escalate,
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
}

type servicePodSettings struct {
	resources      corev1.ResourceRequirements
	serviceAccount string
	ownerName      string
	ownerUID       types.UID
}

func servicePodSettingsFromEnv() (servicePodSettings, error) {
	cpuRequest, cpuRequestRaw, err := parsePodQuantity(environment.ServicePodCPURequest, environment.ServicePodCPURequestDefault)
	if err != nil {
		return servicePodSettings{}, err
	}

	memoryRequest, memoryRequestRaw, err := parsePodQuantity(environment.ServicePodMemoryRequest, environment.ServicePodMemoryRequestDefault)
	if err != nil {
		return servicePodSettings{}, err
	}

	cpuLimit, cpuLimitRaw, err := parsePodQuantity(environment.ServicePodCPULimit, environment.ServicePodCPULimitDefault)
	if err != nil {
		return servicePodSettings{}, err
	}

	memoryLimit, memoryLimitRaw, err := parsePodQuantity(environment.ServicePodMemoryLimit, environment.ServicePodMemoryLimitDefault)
	if err != nil {
		return servicePodSettings{}, err
	}

	ephemeral, _, err := parsePodQuantity(environment.ServicePodEphemeralStorageLimit, environment.ServicePodEphemeralStorageLimitDefault)
	if err != nil {
		return servicePodSettings{}, err
	}

	if cpuLimit.Cmp(cpuRequest) < 0 {
		return servicePodSettings{}, fmt.Errorf("%s=%q is below %s=%q", environment.ServicePodCPULimit, cpuLimitRaw, environment.ServicePodCPURequest, cpuRequestRaw)
	}

	if memoryLimit.Cmp(memoryRequest) < 0 {
		return servicePodSettings{}, fmt.Errorf("%s=%q is below %s=%q", environment.ServicePodMemoryLimit, memoryLimitRaw, environment.ServicePodMemoryRequest, memoryRequestRaw)
	}

	ownerName, ownerUID, err := podOwnerFromEnv()
	if err != nil {
		return servicePodSettings{}, err
	}

	return servicePodSettings{
		resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    cpuRequest,
				corev1.ResourceMemory: memoryRequest,
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:              cpuLimit,
				corev1.ResourceMemory:           memoryLimit,
				corev1.ResourceEphemeralStorage: ephemeral,
			},
		},
		serviceAccount: strings.TrimSpace(os.Getenv(environment.ServicePodServiceAccount)),
		ownerName:      ownerName,
		ownerUID:       ownerUID,
	}, nil
}

func parsePodQuantity(name, fallback string) (resource.Quantity, string, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		raw = fallback
	}

	quantity, err := resource.ParseQuantity(raw)
	if err != nil || quantity.Sign() <= 0 {
		return resource.Quantity{}, raw, fmt.Errorf("%s=%q is not a Kubernetes quantity", name, raw)
	}

	return quantity, raw, nil
}

func podOwnerFromEnv() (string, types.UID, error) {
	name := strings.TrimSpace(os.Getenv(environment.PodName))
	uid := strings.TrimSpace(os.Getenv(environment.PodUID))
	if name == "" && uid == "" {
		return "", "", nil
	}

	if name == "" {
		return "", "", fmt.Errorf("%s is set but %s is empty", environment.PodUID, environment.PodName)
	}

	if uid == "" {
		return "", "", fmt.Errorf("%s is set but %s is empty", environment.PodName, environment.PodUID)
	}

	return name, types.UID(uid), nil
}

func (e *engine) Start(ctx context.Context, image, name string) (Container, error) {
	if image == "" {
		return nil, fmt.Errorf("image is empty")
	}

	if name == "" {
		return nil, fmt.Errorf("name is empty")
	}

	e.startMu.Lock()
	defer e.startMu.Unlock()

	limit, err := environment.GetServicePodMaxRunning()
	if err != nil {
		return nil, err
	}
	running, err := e.countServicePods(ctx, limit)
	if err != nil {
		return nil, err
	}
	if running >= limit {
		return nil, &PodCapError{Running: running, Limit: limit}
	}

	policy, err := ServicePullPolicy(image)
	if err != nil {
		return nil, err
	}
	pod := e.newServicePod(image, name, ohlcProviderFromContext(ctx), policy)

	created, err := e.client.CoreV1().Pods(e.namespace).Create(ctx, pod, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("error creating pod: %w", err)
	}

	return e.wrap(created), nil
}

// CountRunning reports service pods that are up or still starting.
// A succeeded or failed pod does not count. The lock is the same one Start
// holds across the count and the create.
func (e *engine) CountRunning(ctx context.Context) (int, error) {
	e.startMu.Lock()
	defer e.startMu.Unlock()
	return e.countServicePods(ctx, 0)
}

const (
	servicePodListLimit = 128
	servicePodListPages = 8
)

// countServicePods lists service pods. stopAt above zero returns once that
// many occupy a slot, which is enough to refuse a start. A list that does
// not finish is an error: guessing under the cap would start another pod.
func (e *engine) countServicePods(ctx context.Context, stopAt int) (int, error) {
	selector := labels.Set{
		LabelPlatform: LabelPlatformValue,
		LabelType:     LabelTypeService,
	}.String()
	pods := e.client.CoreV1().Pods(e.namespace)
	var n int
	var cont string
	for page := 0; page < servicePodListPages; page++ {
		list, err := pods.List(ctx, metav1.ListOptions{
			LabelSelector: selector,
			Limit:         servicePodListLimit,
			Continue:      cont,
		})
		if err != nil {
			return 0, &PodCountError{Err: fmt.Errorf("error listing service pods: %w", err)}
		}
		for i := range list.Items {
			if servicePodOccupiesSlot(&list.Items[i]) {
				n++
			}
		}
		if stopAt > 0 && n >= stopAt {
			return n, nil
		}
		if list.Continue == "" {
			return n, nil
		}
		cont = list.Continue
	}
	return 0, &PodCountError{Err: fmt.Errorf("service pod list did not finish")}
}

// ServicePodNames lists service pods that still exist. Failed and succeeded
// pods are included: they have not been deleted. A list that does not finish
// returns an error and no names, so a caller cannot treat a short page as
// "the other pods are gone".
func (e *engine) ServicePodNames(ctx context.Context) ([]string, error) {
	selector := labels.Set{
		LabelPlatform: LabelPlatformValue,
		LabelType:     LabelTypeService,
	}.String()
	pods := e.client.CoreV1().Pods(e.namespace)
	names := make([]string, 0)
	var cont string
	for page := 0; page < servicePodListPages; page++ {
		list, err := pods.List(ctx, metav1.ListOptions{
			LabelSelector: selector,
			Limit:         servicePodListLimit,
			Continue:      cont,
		})
		if err != nil {
			return nil, fmt.Errorf("error listing service pods: %w", err)
		}
		for i := range list.Items {
			if !isServicePod(&list.Items[i]) {
				continue
			}
			name := strings.TrimSpace(list.Items[i].Name)
			if name == "" {
				return nil, fmt.Errorf("service pod name is empty")
			}
			names = append(names, name)
		}
		if list.Continue == "" {
			return names, nil
		}
		cont = list.Continue
	}
	return nil, fmt.Errorf("service pod list did not finish")
}

// servicePodOccupiesSlot is a service pod that is not finished. Pending,
// running, and a pod that is still being deleted all count. Succeeded and
// Failed do not.
func servicePodOccupiesSlot(pod *corev1.Pod) bool {
	if !isServicePod(pod) {
		return false
	}
	switch pod.Status.Phase {
	case corev1.PodSucceeded, corev1.PodFailed:
		return false
	case corev1.PodPending, corev1.PodRunning, corev1.PodUnknown:
		return true
	default:
		return true
	}
}

func (e *engine) newServicePod(image, name, provider string, policy corev1.PullPolicy) *corev1.Pod {
	// A crashed or failed service must stay down. RestartPolicy Always would
	// hide the failure from the status the start records.
	autoMount := false
	// The default injects every Service in the namespace as an env var.
	links := false
	grace := servicePodGraceSeconds
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: e.namespace,
			Labels:    workerLabels(name),
		},
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			// One second, then SIGKILL. The default 30s leaves the check pod
			// Running after Delete, and register waits until the pod is gone.
			TerminationGracePeriodSeconds: &grace,
			AutomountServiceAccountToken:  &autoMount,
			EnableServiceLinks:            &links,
			SecurityContext:               servicePodSecurity(),
			Containers: []corev1.Container{{
				Name:            "service",
				Image:           image,
				ImagePullPolicy: policy,
				SecurityContext: serviceContainerSecurity(),
				Env:             serviceEnv(provider),
				Resources:       e.resources,
				Ports: []corev1.ContainerPort{{
					Name:          "grpc",
					ContainerPort: grpcPort,
					Protocol:      corev1.ProtocolTCP,
				}},
			}},
		},
	}

	if e.serviceAccount != "" {
		pod.Spec.ServiceAccountName = e.serviceAccount
	}

	// Both empty means the broker is not running as a Pod (tests, kubeconfig).
	// BlockOwnerDeletion stays unset so a delete of the broker is not blocked.
	if e.ownerName != "" {
		pod.OwnerReferences = []metav1.OwnerReference{{
			APIVersion: "v1",
			Kind:       "Pod",
			Name:       e.ownerName,
			UID:        e.ownerUID,
		}}
	}

	if dns1123Label.MatchString(name) {
		pod.Spec.Hostname = name
	}

	return pod
}

// ImageDigest reads the service container's image ID and returns its sha256.
// An empty image ID is an empty digest, not an error: the caller decides
// whether that image may run without one.
func (e *engine) ImageDigest(ctx context.Context, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("name is empty")
	}
	pod, err := e.client.CoreV1().Pods(e.namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("error getting pod %s: %w", name, err)
	}
	if !isServicePod(pod) {
		return "", fmt.Errorf("pod %s is not a service pod", name)
	}
	imageID, err := serviceContainerImageID(pod)
	if err != nil {
		return "", err
	}
	digest, err := RegistryDigest(imageID)
	if err != nil {
		return "", fmt.Errorf("pod %s image id: %w", name, err)
	}
	return digest, nil
}

// serviceContainerImageID is the service container's image ID.
// A pod with no container status has not recorded one yet.
// Two service statuses with different IDs are refused.
func serviceContainerImageID(pod *corev1.Pod) (string, error) {
	if pod == nil {
		return "", fmt.Errorf("pod is missing")
	}
	var found string
	var saw bool
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name != "" && status.Name != "service" {
			continue
		}
		saw = true
		id := strings.TrimSpace(status.ImageID)
		if id == "" {
			continue
		}
		if found != "" && found != id {
			return "", fmt.Errorf("pod reports more than one image id")
		}
		found = id
	}
	if !saw {
		return "", fmt.Errorf("pod has no service container status")
	}
	return found, nil
}

func (e *engine) Remove(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("name is empty")
	}

	pods := e.client.CoreV1().Pods(e.namespace)

	pod, err := pods.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("error getting pod %s: %w", name, err)
	}

	if !isServicePod(pod) {
		return fmt.Errorf("pod %s is not a service pod", name)
	}

	// UID is the pod Get just returned. A recreate with the same name has
	// another UID, and this delete must not remove that pod.
	uid := pod.UID
	err = pods.Delete(ctx, name, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &uid},
	})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("error deleting pod %s: %w", name, err)
	}

	return e.waitPodGone(ctx, name)
}

func (e *engine) waitPodGone(ctx context.Context, name string) error {
	pods := e.client.CoreV1().Pods(e.namespace)
	ticker := time.NewTicker(serviceRunningPoll)
	defer ticker.Stop()
	for {
		_, err := pods.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("error getting pod %s: %w", name, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("pod %s is still running: %w", name, ctx.Err())
		case <-ticker.C:
		}
	}
}

func isServicePod(pod *corev1.Pod) bool {
	if pod == nil || pod.Labels == nil {
		return false
	}

	return pod.Labels[LabelPlatform] == LabelPlatformValue && pod.Labels[LabelType] == LabelTypeService
}

const (
	reasonErrImagePull     = "ErrImagePull"
	reasonImagePullBackOff = "ImagePullBackOff"

	// servicePodGraceSeconds is how long a deleted check pod may ignore
	// SIGTERM before the kubelet kills it. The default 30s outlasts the
	// register step that requires the pod to be gone.
	servicePodGraceSeconds int64 = 1

	// ServiceRunningWait is how long a start waits for the pod to run.
	// Registration returns before this wait. The status step polls for
	// 30 seconds, so the wait stays well inside that poll. The user
	// sentence names this duration.
	ServiceRunningWait = 10 * time.Second
	serviceRunningPoll = 200 * time.Millisecond
)

// ImagePullError is a pod the kubelet could not pull. Reason is
// ErrImagePull or ImagePullBackOff. The first one ends the wait.
type ImagePullError struct {
	Image  string
	Reason string
}

func (e *ImagePullError) Error() string {
	return fmt.Sprintf("couldn't pull image %s: %s", e.Image, e.Reason)
}

// PodPhaseFailed and PodPhaseSucceeded are the pod phases PodExitError
// reports. They match the Kubernetes phase strings.
const (
	PodPhaseFailed    = "Failed"
	PodPhaseSucceeded = "Succeeded"
)

// PodExitError is a pod that reached Failed or Succeeded before it was
// running. Reason is the kubelet's short token, such as OOMKilled, when
// that token is safe to show. The container log is not included: it can
// contain credentials the image printed, and the pod is deleted after
// this error is returned.
type PodExitError struct {
	Name   string
	Phase  string
	Reason string
}

func (e *PodExitError) Error() string {
	if e == nil {
		return "pod exited before running"
	}
	phase := e.Phase
	if phase == "" {
		phase = "exited"
	}
	if e.Reason == "" {
		return fmt.Sprintf("pod %s is %s", e.Name, phase)
	}
	return fmt.Sprintf("pod %s is %s: %s", e.Name, phase, e.Reason)
}

// NotRunningError is a pod that was neither running nor a pull failure
// nor a terminal phase when the wait ended.
type NotRunningError struct {
	Name string
}

func (e *NotRunningError) Error() string {
	return fmt.Sprintf("pod %s did not start running", e.Name)
}

var errPodPending = errors.New("pod pending")

// WaitRunning polls the pod until it is running or the kubelet reports
// ErrImagePull or ImagePullBackOff. A pull failure returns at once.
func (e *engine) WaitRunning(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("name is empty")
	}

	waitCtx, cancel := context.WithTimeout(ctx, ServiceRunningWait)
	defer cancel()

	ticker := time.NewTicker(serviceRunningPoll)
	defer ticker.Stop()

	for {
		err := e.observePod(waitCtx, name)
		if errors.Is(err, errPodPending) {
			select {
			case <-waitCtx.Done():
				return &NotRunningError{Name: name}
			case <-ticker.C:
			}
			continue
		}

		var pull *ImagePullError
		if errors.As(err, &pull) {
			return err
		}

		// A pod that already exited is not a timeout, even when the wait
		// deadline has also passed.
		var exited *PodExitError
		if errors.As(err, &exited) {
			return err
		}

		if err != nil && waitCtx.Err() != nil {
			return &NotRunningError{Name: name}
		}

		return err
	}
}

func (e *engine) observePod(ctx context.Context, name string) error {
	pod, err := e.client.CoreV1().Pods(e.namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("error getting pod %s: %w", name, err)
	}

	if reason, image, failed := imagePullFailure(pod); failed {
		return &ImagePullError{Image: image, Reason: reason}
	}

	if pod.Status.Phase == corev1.PodRunning {
		return nil
	}

	// RestartPolicy Never leaves a crash or a finished process in a terminal
	// phase. Waiting out the timeout would report the same failure later,
	// and Remove then deletes the pod, so the reason has to be read now.
	// The container log is left unread: it can contain credentials.
	if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
		return &PodExitError{
			Name:   name,
			Phase:  string(pod.Status.Phase),
			Reason: podExitReason(pod),
		}
	}

	return errPodPending
}

func podExitReason(pod *corev1.Pod) string {
	if pod == nil {
		return ""
	}
	if reason := terminatedReason(pod.Status.ContainerStatuses); reason != "" {
		return reason
	}
	if reason := terminatedReason(pod.Status.InitContainerStatuses); reason != "" {
		return reason
	}
	return safeReason(pod.Status.Reason)
}

func terminatedReason(statuses []corev1.ContainerStatus) string {
	var fallback string
	for _, status := range statuses {
		term := status.State.Terminated
		if term == nil {
			continue
		}
		reason := safeReason(term.Reason)
		if reason == "" {
			continue
		}
		if status.Name == "service" {
			return reason
		}
		if fallback == "" {
			fallback = reason
		}
	}
	return fallback
}

// safeReason keeps a kubelet reason token. A message, a path, or anything
// with punctuation is dropped so it cannot land in a stored sentence.
func safeReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 64 {
		return ""
	}
	for _, r := range reason {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return ""
		}
	}
	return reason
}

func imagePullFailure(pod *corev1.Pod) (reason, image string, failed bool) {
	if len(pod.Spec.Containers) > 0 {
		image = pod.Spec.Containers[0].Image
	}

	for _, status := range pod.Status.ContainerStatuses {
		waiting := status.State.Waiting
		if waiting == nil {
			continue
		}

		if waiting.Reason != reasonErrImagePull && waiting.Reason != reasonImagePullBackOff {
			continue
		}

		if status.Image != "" {
			image = status.Image
		}

		return waiting.Reason, image, true
	}

	return "", "", false
}

func (e *engine) StopAll(ctx context.Context, _ bool) error {
	selector := labels.Set{
		LabelPlatform: LabelPlatformValue,
		LabelType:     LabelTypeService,
	}.String()

	pods := e.client.CoreV1().Pods(e.namespace)

	list, err := pods.List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return fmt.Errorf("error listing pods: %w", err)
	}

	for i := range list.Items {
		err := pods.Delete(ctx, list.Items[i].Name, metav1.DeleteOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("error deleting pod %s: %w", list.Items[i].Name, err)
		}
	}

	remaining, err := pods.List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return fmt.Errorf("error listing pods: %w", err)
	}

	if len(remaining.Items) > 0 {
		return fmt.Errorf("expected no service pods, but found %d", len(remaining.Items))
	}

	return nil
}

func (c *container) getPod() (*corev1.Pod, error) {
	pod, err := c.client.CoreV1().Pods(c.namespace).Get(context.Background(), c.name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("error getting pod: %w", err)
	}

	return pod, nil
}

func (c *container) GetStatus() (string, error) {
	pod, err := c.getPod()
	if err != nil {
		return "", err
	}

	if pod.Status.Phase == "" {
		return "pending", nil
	}

	return strings.ToLower(string(pod.Status.Phase)), nil
}

func (c *container) GetHealth() (string, error) {
	pod, err := c.getPod()
	if err != nil {
		return "", err
	}

	return podHealth(pod), nil
}

func (c *container) GetIpAddress() (string, error) {
	pod, err := c.getPod()
	if err != nil {
		return "", err
	}

	if ip := strings.TrimSpace(pod.Status.PodIP); ip != "" {
		return ip, nil
	}

	if app := pod.Labels[LabelAppName]; app != "" {
		return app, nil
	}

	return pod.Name, nil
}

func (c *container) GetConnectionString() (string, error) {
	host, err := c.GetIpAddress()
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("%s:%d", host, grpcPort), nil
}

func (c *container) Stop() error {
	err := c.client.CoreV1().Pods(c.namespace).Delete(context.Background(), c.name, metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("error deleting pod: %w", err)
	}

	return nil
}

// pickPod prefers a Ready pod that is not being deleted. During a rollout
// the old pod keeps reporting Ready for a moment after it gets a
// DeletionTimestamp, and a caller that picked it would hold an address
// that disappears with that pod.
func pickPod(pods []corev1.Pod) *corev1.Pod {
	for i := range pods {
		if pods[i].DeletionTimestamp != nil {
			continue
		}

		if podHealth(&pods[i]) == HealthHealthy {
			return &pods[i]
		}
	}

	for i := range pods {
		if pods[i].DeletionTimestamp == nil {
			return &pods[i]
		}
	}

	return &pods[0]
}

func podHealth(pod *corev1.Pod) string {
	for _, cond := range pod.Status.Conditions {
		if cond.Type != corev1.PodReady {
			continue
		}

		if cond.Status == corev1.ConditionTrue {
			return HealthHealthy
		}

		if pod.Status.Phase == corev1.PodPending {
			return HealthStarting
		}

		return HealthUnhealthy
	}

	switch pod.Status.Phase {
	case corev1.PodRunning:
		return HealthHealthy
	case corev1.PodPending, "":
		return HealthStarting
	case corev1.PodSucceeded, corev1.PodFailed, corev1.PodUnknown:
		return HealthUnhealthy
	default:
		return HealthUnhealthy
	}
}

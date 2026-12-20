package container

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	ktesting "k8s.io/client-go/testing"
)

const testNamespace = "foreverbull"

func testEngine(t *testing.T, objects ...runtime.Object) Engine {
	t.Helper()
	environment.SetupForTest(t)

	eng, err := NewEngineWithClient(fake.NewSimpleClientset(objects...), testNamespace)
	require.NoError(t, err)

	return eng
}

func envValue(t *testing.T, env []corev1.EnvVar, name string) string {
	t.Helper()

	for _, item := range env {
		if item.Name == name {
			return item.Value
		}
	}

	t.Fatalf("missing env %s", name)

	return ""
}

func TestStartCreatesLabeledPodWithBrokerEnv(t *testing.T) {
	environment.SetupForTest(t)

	eng := testEngine(t)
	got, err := eng.Start(context.Background(), "lhjnilsson/strategy:local", "worker-1")
	require.NoError(t, err)
	require.NotNil(t, got)

	pod, err := eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "worker-1", metav1.GetOptions{},
	)
	require.NoError(t, err)
	require.Equal(t, LabelPlatformValue, pod.Labels[LabelPlatform])
	require.Equal(t, LabelTypeService, pod.Labels[LabelType])
	require.Equal(t, "worker-1", pod.Labels[LabelAppName])
	require.Equal(t, "lhjnilsson/strategy:local", pod.Spec.Containers[0].Image)
	require.Equal(t, "worker-1", pod.Spec.Hostname)
	require.NotNil(t, pod.Spec.SecurityContext)
	require.True(t, *pod.Spec.SecurityContext.RunAsNonRoot)
	require.Equal(t, int64(10001), *pod.Spec.SecurityContext.RunAsUser)
	require.Equal(t, corev1.SeccompProfileTypeRuntimeDefault, pod.Spec.SecurityContext.SeccompProfile.Type)
	containerSecurity := pod.Spec.Containers[0].SecurityContext
	require.NotNil(t, containerSecurity)
	require.False(t, *containerSecurity.AllowPrivilegeEscalation)
	require.Equal(t, []corev1.Capability{"ALL"}, containerSecurity.Capabilities.Drop)
	require.True(t, *containerSecurity.RunAsNonRoot)
	require.Equal(t, int64(10001), *containerSecurity.RunAsUser)

	env := pod.Spec.Containers[0].Env
	require.Equal(t, environment.GetServerAddress(), envValue(t, env, "BROKER_HOSTNAME"))
	require.Equal(t, environment.GetGRPCPort(), envValue(t, env, "BROKER_PORT"))
	require.Equal(t, environment.GetLogLevel(), envValue(t, env, "LOGLEVEL"))
	require.False(t, envSet(env, "STORAGE_ENDPOINT"))
	require.False(t, envSet(env, OHLCProviderEnv))
	require.False(t, envSet(env, "DATABASE_URL"))
	require.False(t, envSet(env, "STORAGE_ACCESS_KEY"))
	require.False(t, envSet(env, "STORAGE_SECRET_KEY"))
	require.Equal(t, corev1.RestartPolicyNever, pod.Spec.RestartPolicy)
	require.NotNil(t, pod.Spec.TerminationGracePeriodSeconds)
	require.Equal(t, servicePodGraceSeconds, *pod.Spec.TerminationGracePeriodSeconds)
	require.NotNil(t, pod.Spec.EnableServiceLinks)
	require.False(t, *pod.Spec.EnableServiceLinks)
	require.Empty(t, pod.Spec.ServiceAccountName)
	require.Empty(t, pod.OwnerReferences)
	require.Equal(t, corev1.PullIfNotPresent, pod.Spec.Containers[0].ImagePullPolicy)
	requireServicePodResources(t, pod)
	for _, item := range env {
		require.NotContains(t, item.Value, environment.GetPostgresURL())
		require.NotContains(t, item.Value, environment.GetMinioAccessKey())
		require.NotContains(t, item.Value, environment.GetMinioSecretKey())
	}
}

func TestStartPullPolicy(t *testing.T) {
	environment.SetupForTest(t)
	eng := testEngine(t)

	_, err := eng.Start(context.Background(), "lhjnilsson/strategy:local", "worker-local")
	require.NoError(t, err)
	local, err := eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "worker-local", metav1.GetOptions{},
	)
	require.NoError(t, err)
	require.Equal(t, corev1.PullIfNotPresent, local.Spec.Containers[0].ImagePullPolicy)

	_, err = eng.Start(context.Background(), "ghcr.io/acme/algo:v1", "worker-remote")
	require.NoError(t, err)
	remote, err := eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "worker-remote", metav1.GetOptions{},
	)
	require.NoError(t, err)
	require.Equal(t, corev1.PullAlways, remote.Spec.Containers[0].ImagePullPolicy)

	digest := "sha256:" + strings.Repeat("ab", 32)
	_, err = eng.Start(context.Background(), "ghcr.io/acme/algo@"+digest, "worker-digest")
	require.NoError(t, err)
	pinned, err := eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "worker-digest", metav1.GetOptions{},
	)
	require.NoError(t, err)
	require.Equal(t, "ghcr.io/acme/algo@"+digest, pinned.Spec.Containers[0].Image)
	require.Equal(t, corev1.PullIfNotPresent, pinned.Spec.Containers[0].ImagePullPolicy)
}

func TestStartPullPolicyOverride(t *testing.T) {
	t.Setenv(environment.ServicePodPullPolicy, "Never")
	eng := testEngine(t)
	_, err := eng.Start(context.Background(), "ghcr.io/acme/algo:v1", "worker-never")
	require.NoError(t, err)
	pod, err := eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "worker-never", metav1.GetOptions{},
	)
	require.NoError(t, err)
	require.Equal(t, corev1.PullNever, pod.Spec.Containers[0].ImagePullPolicy)

	t.Setenv(environment.ServicePodPullPolicy, "Sometimes")
	_, err = eng.Start(context.Background(), "ghcr.io/acme/algo:v1", "worker-bad")
	require.EqualError(t, err, `SERVICE_POD_PULL_POLICY="Sometimes" is not a Kubernetes image pull policy; set it to Always, IfNotPresent, or Never`)
}

func TestImageDigestReadsTheServiceContainer(t *testing.T) {
	digest := "sha256:" + strings.Repeat("cd", 32)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "worker-1",
			Namespace: testNamespace,
			Labels:    workerLabels("worker-1"),
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:    "service",
				Image:   "ghcr.io/acme/algo:v1",
				ImageID: "docker-pullable://ghcr.io/acme/algo@" + digest,
			}},
		},
	}
	eng := testEngine(t, pod)
	got, err := eng.(ImageDigester).ImageDigest(context.Background(), "worker-1")
	require.NoError(t, err)
	require.Equal(t, digest, got)
}

func TestImageDigestRefusesALocalImageID(t *testing.T) {
	digest := "sha256:" + strings.Repeat("ab", 32)
	for _, imageID := range []string{
		digest,
		"docker://sha256:" + strings.Repeat("AB", 32),
	} {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "worker-1",
				Namespace: testNamespace,
				Labels:    workerLabels("worker-1"),
			},
			Status: corev1.PodStatus{
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:    "service",
					Image:   "ghcr.io/acme/algo:v1",
					ImageID: imageID,
				}},
			},
		}
		eng := testEngine(t, pod)
		got, err := eng.(ImageDigester).ImageDigest(context.Background(), "worker-1")
		require.NoError(t, err, imageID)
		require.Empty(t, got, imageID)
	}
}

func TestStartSetsOHLCProviderFromContext(t *testing.T) {
	environment.SetupForTest(t)

	eng := testEngine(t)
	ctx := WithOHLCProvider(context.Background(), "stooq")
	_, err := eng.Start(ctx, "lhjnilsson/strategy:local", "worker-stooq")
	require.NoError(t, err)

	pod, err := eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "worker-stooq", metav1.GetOptions{},
	)
	require.NoError(t, err)
	require.Equal(t, "stooq", envValue(t, pod.Spec.Containers[0].Env, OHLCProviderEnv))
}

func requireServicePodResources(t *testing.T, pod *corev1.Pod) {
	t.Helper()

	resources := pod.Spec.Containers[0].Resources
	require.Equal(t, "100m", resources.Requests.Cpu().String())
	require.Equal(t, "256Mi", resources.Requests.Memory().String())
	require.Equal(t, "1", resources.Limits.Cpu().String())
	require.Equal(t, "1Gi", resources.Limits.Memory().String())
	ephemeral := resources.Limits[corev1.ResourceEphemeralStorage]
	require.Equal(t, "1Gi", ephemeral.String())
}

func TestStartSetsTheServiceAccountAndKeepsAutomountOff(t *testing.T) {
	t.Setenv(environment.ServicePodServiceAccount, "foreverbull-service")
	eng := testEngine(t)
	_, err := eng.Start(context.Background(), "img:tag", "worker-1")
	require.NoError(t, err)

	pod, err := eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "worker-1", metav1.GetOptions{},
	)
	require.NoError(t, err)
	require.Equal(t, "foreverbull-service", pod.Spec.ServiceAccountName)
	require.NotNil(t, pod.Spec.AutomountServiceAccountToken)
	require.False(t, *pod.Spec.AutomountServiceAccountToken)
}

func TestStartSetsAnOwnerReferenceWhenBothEnvAreSet(t *testing.T) {
	t.Setenv(environment.PodName, "foreverbull-abc")
	t.Setenv(environment.PodUID, "11111111-2222-3333-4444-555555555555")
	eng := testEngine(t)
	_, err := eng.Start(context.Background(), "img:tag", "worker-1")
	require.NoError(t, err)

	pod, err := eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "worker-1", metav1.GetOptions{},
	)
	require.NoError(t, err)
	require.Len(t, pod.OwnerReferences, 1)
	ref := pod.OwnerReferences[0]
	require.Equal(t, "v1", ref.APIVersion)
	require.Equal(t, "Pod", ref.Kind)
	require.Equal(t, "foreverbull-abc", ref.Name)
	require.Equal(t, types.UID("11111111-2222-3333-4444-555555555555"), ref.UID)
	require.Nil(t, ref.BlockOwnerDeletion)
	require.Nil(t, ref.Controller)
}

func TestNewEngineRejectsOneOwnerEnv(t *testing.T) {
	t.Setenv(environment.PodName, "foreverbull-abc")
	t.Setenv(environment.PodUID, "")
	_, err := NewEngine()
	require.EqualError(t, err, "POD_NAME is set but POD_UID is empty")

	t.Setenv(environment.PodName, "")
	t.Setenv(environment.PodUID, "uid-1")
	_, err = NewEngine()
	require.EqualError(t, err, "POD_UID is set but POD_NAME is empty")
}

func TestNewEngineRejectsABadQuantity(t *testing.T) {
	t.Setenv(environment.ServicePodCPURequest, "nope")
	_, err := NewEngine()
	require.Error(t, err)
	require.Contains(t, err.Error(), `SERVICE_POD_CPU_REQUEST="nope"`)
}

func TestNewEngineRejectsAZeroOrNegativeQuantity(t *testing.T) {
	for _, value := range []string{"0", "0Mi", "-1"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv(environment.ServicePodMemoryLimit, value)
			_, err := NewEngine()
			require.Error(t, err)
			require.Contains(t, err.Error(), environment.ServicePodMemoryLimit+`="`+value+`"`)
		})
	}
}

func TestNewEngineRejectsALimitBelowItsRequest(t *testing.T) {
	t.Setenv(environment.ServicePodMemoryRequest, "256Mi")
	t.Setenv(environment.ServicePodMemoryLimit, "128Mi")
	_, err := NewEngine()
	require.Error(t, err)
	require.Contains(t, err.Error(), `SERVICE_POD_MEMORY_LIMIT="128Mi"`)
	require.Contains(t, err.Error(), `SERVICE_POD_MEMORY_REQUEST="256Mi"`)
}

func TestNewEngineAllowsALimitEqualToItsRequest(t *testing.T) {
	t.Setenv(environment.ServicePodCPURequest, "100m")
	t.Setenv(environment.ServicePodCPULimit, "100m")
	eng, err := NewEngineWithClient(fake.NewSimpleClientset(), testNamespace)
	require.NoError(t, err)
	require.NotNil(t, eng)
}

func TestRemoveDeletesAServicePod(t *testing.T) {
	eng := testEngine(t)
	_, err := eng.Start(context.Background(), "img:tag", "worker-1")
	require.NoError(t, err)

	require.NoError(t, eng.Remove(context.Background(), "worker-1"))

	_, err = eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "worker-1", metav1.GetOptions{},
	)
	require.True(t, apierrors.IsNotFound(err))
}

func TestRemoveDeletesThePodUIDItRead(t *testing.T) {
	eng := testEngine(t)
	_, err := eng.Start(context.Background(), "img:tag", "worker-1")
	require.NoError(t, err)
	pods := eng.(*engine).client.CoreV1().Pods(testNamespace)
	pod, err := pods.Get(context.Background(), "worker-1", metav1.GetOptions{})
	require.NoError(t, err)
	// The fake client does not assign a UID. The apiserver does, and Remove
	// must pass through the UID it read.
	pod.UID = types.UID("11111111-2222-3333-4444-555555555555")
	_, err = pods.Update(context.Background(), pod, metav1.UpdateOptions{})
	require.NoError(t, err)

	client := eng.(*engine).client.(*fake.Clientset)
	var got types.UID
	client.PrependReactor("delete", "pods", func(action ktesting.Action) (bool, runtime.Object, error) {
		del := action.(ktesting.DeleteAction)
		opts := del.GetDeleteOptions()
		require.NotNil(t, opts.Preconditions)
		require.NotNil(t, opts.Preconditions.UID)
		got = *opts.Preconditions.UID
		return false, nil, nil
	})

	require.NoError(t, eng.Remove(context.Background(), "worker-1"))
	require.Equal(t, pod.UID, got)
}

func TestRemoveLeavesAPodWhenTheUIDPreconditionFails(t *testing.T) {
	eng := testEngine(t)
	_, err := eng.Start(context.Background(), "img:tag", "worker-1")
	require.NoError(t, err)

	client := eng.(*engine).client.(*fake.Clientset)
	client.PrependReactor("delete", "pods", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewConflict(
			schema.GroupResource{Resource: "pods"}, "worker-1", errors.New("uid precondition failed"),
		)
	})

	err = eng.Remove(context.Background(), "worker-1")
	require.ErrorContains(t, err, "uid precondition failed")

	_, err = eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "worker-1", metav1.GetOptions{},
	)
	require.NoError(t, err)
}

func TestRemoveMissingPodIsSuccess(t *testing.T) {
	eng := testEngine(t)
	require.NoError(t, eng.Remove(context.Background(), "missing"))
}

func TestRemoveRefusesAPodThatIsNotAService(t *testing.T) {
	kept := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "zipline-keep",
			Namespace: testNamespace,
			Labels: map[string]string{
				LabelPlatform: LabelPlatformValue,
				LabelAppName:  "zipline",
			},
		},
	}
	eng := testEngine(t, kept)

	err := eng.Remove(context.Background(), "zipline-keep")
	require.ErrorContains(t, err, "pod zipline-keep is not a service pod")

	_, err = eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "zipline-keep", metav1.GetOptions{},
	)
	require.NoError(t, err)
}

func TestRemoveDoesNotDeleteAPodFoundOnlyByLabel(t *testing.T) {
	other := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "other-name",
			Namespace: testNamespace,
			Labels:    workerLabels("worker-1"),
		},
	}
	eng := testEngine(t, other)

	require.NoError(t, eng.Remove(context.Background(), "worker-1"))

	_, err := eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "other-name", metav1.GetOptions{},
	)
	require.NoError(t, err)
}

func envSet(env []corev1.EnvVar, name string) bool {
	for _, item := range env {
		if item.Name == name {
			return true
		}
	}
	return false
}

func TestGetByNameAndLabel(t *testing.T) {
	zipline := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "zipline-7d9c8b-abcde",
			Namespace: testNamespace,
			Labels: map[string]string{
				LabelAppName:  "zipline",
				LabelPlatform: LabelPlatformValue,
			},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			PodIP: "10.1.2.3",
			Conditions: []corev1.PodCondition{{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			}},
		},
	}

	eng := testEngine(t, zipline)

	byLabel, err := eng.Get(context.Background(), "zipline")
	require.NoError(t, err)

	conn, err := byLabel.GetConnectionString()
	require.NoError(t, err)
	require.Equal(t, "10.1.2.3:50055", conn)

	ip, err := byLabel.GetIpAddress()
	require.NoError(t, err)
	require.Equal(t, "10.1.2.3", ip)

	health, err := byLabel.GetHealth()
	require.NoError(t, err)
	require.Equal(t, HealthHealthy, health)

	status, err := byLabel.GetStatus()
	require.NoError(t, err)
	require.Equal(t, "running", status)

	byName, err := eng.Get(context.Background(), "zipline-7d9c8b-abcde")
	require.NoError(t, err)
	conn, err = byName.GetConnectionString()
	require.NoError(t, err)
	require.Equal(t, "10.1.2.3:50055", conn)
}

func TestGetZiplineFallsBackToServiceDNS(t *testing.T) {
	zipline := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "zipline-aaaa",
			Namespace: testNamespace,
			Labels: map[string]string{
				LabelAppName: "zipline",
			},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}

	eng := testEngine(t, zipline)
	got, err := eng.Get(context.Background(), "zipline")
	require.NoError(t, err)

	conn, err := got.GetConnectionString()
	require.NoError(t, err)
	require.Equal(t, "zipline:50055", conn)
}

func TestGetMissingWorkload(t *testing.T) {
	eng := testEngine(t)
	_, err := eng.Get(context.Background(), "missing")
	require.Error(t, err)
	require.Contains(t, err.Error(), "not found")
}

func TestGetPrefersReadyReplica(t *testing.T) {
	pending := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "zipline-pending",
			Namespace: testNamespace,
			Labels:    map[string]string{LabelAppName: "zipline"},
		},
		Status: corev1.PodStatus{Phase: corev1.PodPending, PodIP: "10.0.0.1"},
	}
	ready := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "zipline-ready",
			Namespace: testNamespace,
			Labels:    map[string]string{LabelAppName: "zipline"},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			PodIP: "10.0.0.2",
			Conditions: []corev1.PodCondition{{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			}},
		},
	}

	eng := testEngine(t, pending, ready)
	got, err := eng.Get(context.Background(), "zipline")
	require.NoError(t, err)

	ip, err := got.GetIpAddress()
	require.NoError(t, err)
	require.Equal(t, "10.0.0.2", ip)
}

func TestHealthFromPodConditions(t *testing.T) {
	cases := []struct {
		name   string
		status corev1.PodStatus
		want   string
	}{
		{
			name: "ready",
			status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{{
					Type:   corev1.PodReady,
					Status: corev1.ConditionTrue,
				}},
			},
			want: HealthHealthy,
		},
		{
			name:   "pending",
			status: corev1.PodStatus{Phase: corev1.PodPending},
			want:   HealthStarting,
		},
		{
			name: "unready-running",
			status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{{
					Type:   corev1.PodReady,
					Status: corev1.ConditionFalse,
				}},
			},
			want: HealthUnhealthy,
		},
		{
			name:   "failed",
			status: corev1.PodStatus{Phase: corev1.PodFailed},
			want:   HealthUnhealthy,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: testNamespace},
				Status:     tc.status,
			}
			eng := testEngine(t, pod)
			got, err := eng.Get(context.Background(), "p")
			require.NoError(t, err)
			health, err := got.GetHealth()
			require.NoError(t, err)
			require.Equal(t, tc.want, health)
		})
	}
}

func TestStopDeletesPod(t *testing.T) {
	eng := testEngine(t)
	got, err := eng.Start(context.Background(), "img:tag", "svc-a")
	require.NoError(t, err)
	require.NoError(t, got.Stop())

	_, err = eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "svc-a", metav1.GetOptions{},
	)
	require.True(t, apierrors.IsNotFound(err))
}

func TestStopAllDeletesServicePodsOnly(t *testing.T) {
	zipline := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "zipline-keep",
			Namespace: testNamespace,
			Labels: map[string]string{
				LabelAppName:  "zipline",
				LabelPlatform: LabelPlatformValue,
			},
		},
	}
	otherNS := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "worker-other",
			Namespace: "other",
			Labels:    workerLabels("worker-other"),
		},
	}

	eng := testEngine(t, zipline, otherNS)
	_, err := eng.Start(context.Background(), "img:tag", "worker-a")
	require.NoError(t, err)
	_, err = eng.Start(context.Background(), "img:tag", "worker-b")
	require.NoError(t, err)

	require.NoError(t, eng.StopAll(context.Background(), true))

	client := eng.(*engine).client
	_, err = client.CoreV1().Pods(testNamespace).Get(context.Background(), "worker-a", metav1.GetOptions{})
	require.True(t, apierrors.IsNotFound(err))
	_, err = client.CoreV1().Pods(testNamespace).Get(context.Background(), "worker-b", metav1.GetOptions{})
	require.True(t, apierrors.IsNotFound(err))

	kept, err := client.CoreV1().Pods(testNamespace).Get(context.Background(), "zipline-keep", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, "zipline-keep", kept.Name)

	other, err := client.CoreV1().Pods("other").Get(context.Background(), "worker-other", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, "worker-other", other.Name)
}

func TestNewEngineWithClientMissingNamespace(t *testing.T) {
	for _, namespace := range []string{"", " ", "\t"} {
		eng, err := NewEngineWithClient(fake.NewSimpleClientset(), namespace)
		require.Nil(t, eng)
		require.EqualError(t, err, "kubernetes namespace is missing")
	}
}

func TestNewEngineFromKubeconfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path, []byte(`
apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://127.0.0.1:1
    insecure-skip-tls-verify: true
  name: fake
contexts:
- context:
    cluster: fake
    namespace: from-kubeconfig
    user: fake
  name: fake
current-context: fake
users:
- name: fake
  user:
    token: fake
`), 0o600))

	t.Setenv("KUBECONFIG", path)
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	t.Setenv("POD_NAMESPACE", "")
	t.Setenv("KUBERNETES_NAMESPACE", "")

	eng, err := NewEngine()
	require.NoError(t, err)
	require.Equal(t, "from-kubeconfig", eng.(*engine).namespace)
}

func TestNewEngineNamespaceEnvOverridesKubeconfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path, []byte(`
apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://127.0.0.1:1
    insecure-skip-tls-verify: true
  name: fake
contexts:
- context:
    cluster: fake
    namespace: from-kubeconfig
    user: fake
  name: fake
current-context: fake
users:
- name: fake
  user:
    token: fake
`), 0o600))

	t.Setenv("KUBECONFIG", path)
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	t.Setenv("POD_NAMESPACE", "override-ns")

	eng, err := NewEngine()
	require.NoError(t, err)
	require.Equal(t, "override-ns", eng.(*engine).namespace)
}

func TestNewEngineMissingKubeconfig(t *testing.T) {
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	t.Setenv("POD_NAMESPACE", "")
	t.Setenv("KUBERNETES_NAMESPACE", "")

	_, err := NewEngine()
	require.Error(t, err)
}

func TestNewEngineKubernetesNamespaceEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path, []byte(kubeconfigYAML("from-kubeconfig")), 0o600))

	t.Setenv("KUBECONFIG", path)
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	t.Setenv("POD_NAMESPACE", "")
	t.Setenv("KUBERNETES_NAMESPACE", "from-env")

	eng, err := NewEngine()
	require.NoError(t, err)
	require.Equal(t, "from-env", eng.(*engine).namespace)
}

func TestNewEngineMissingKubeconfigNamespace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path, []byte(kubeconfigYAML("")), 0o600))

	t.Setenv("KUBECONFIG", path)
	clearClusterEnv(t)

	eng, err := NewEngine()
	require.Nil(t, eng)
	require.EqualError(t, err, `kubernetes namespace is missing: kubeconfig context "fake" has no namespace`)
}

func TestNewEngineKubeconfigNamespaceDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path, []byte(kubeconfigYAML("default")), 0o600))

	t.Setenv("KUBECONFIG", path)
	clearClusterEnv(t)

	eng, err := NewEngine()
	require.NoError(t, err)
	require.Equal(t, "default", eng.(*engine).namespace)
}

func TestNewEngineUsesServiceAccountNamespaceFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "namespace")
	require.NoError(t, os.WriteFile(path, []byte(" from-file \n"), 0o600))
	useNamespaceFile(t, path)
	useInClusterConfig(t, &rest.Config{Host: "https://127.0.0.1:1"})

	kubeconfig := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(kubeconfig, []byte(kubeconfigYAML("from-kubeconfig")), 0o600))
	t.Setenv("KUBECONFIG", kubeconfig)
	t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
	t.Setenv("KUBERNETES_SERVICE_PORT", "443")
	t.Setenv("POD_NAMESPACE", "")
	t.Setenv("KUBERNETES_NAMESPACE", "")

	eng, err := NewEngine()
	require.NoError(t, err)
	require.Equal(t, "from-file", eng.(*engine).namespace)
}

func TestNewEngineInClusterNamespaceEnvSkipsNamespaceFile(t *testing.T) {
	useNamespaceFile(t, filepath.Join(t.TempDir(), "missing-namespace"))
	useInClusterConfig(t, &rest.Config{Host: "https://127.0.0.1:1"})
	t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
	t.Setenv("KUBERNETES_SERVICE_PORT", "443")
	t.Setenv("POD_NAMESPACE", "from-env")
	t.Setenv("KUBERNETES_NAMESPACE", "")

	eng, err := NewEngine()
	require.NoError(t, err)
	require.Equal(t, "from-env", eng.(*engine).namespace)
}

func TestNewEngineInClusterMissingNamespaceFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "namespace")
	useNamespaceFile(t, path)
	useInClusterConfig(t, &rest.Config{Host: "https://127.0.0.1:1"})
	t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
	t.Setenv("KUBERNETES_SERVICE_PORT", "443")
	t.Setenv("POD_NAMESPACE", "")
	t.Setenv("KUBERNETES_NAMESPACE", "")

	eng, err := NewEngine()
	require.Nil(t, eng)
	require.ErrorContains(t, err, "kubernetes namespace is missing")
	require.ErrorContains(t, err, path)
}

func TestNewEngineMissingServiceAccountVolume(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(path, []byte(kubeconfigYAML("from-kubeconfig")), 0o600))
	t.Setenv("KUBECONFIG", path)
	t.Setenv("KUBERNETES_SERVICE_HOST", "10.0.0.1")
	t.Setenv("KUBERNETES_SERVICE_PORT", "443")

	for _, namespace := range []string{"", "foreverbull"} {
		t.Run("POD_NAMESPACE="+namespace, func(t *testing.T) {
			t.Setenv("POD_NAMESPACE", namespace)
			t.Setenv("KUBERNETES_NAMESPACE", "")

			eng, err := NewEngine()
			require.Nil(t, eng)
			require.ErrorContains(t, err, "kubernetes serviceaccount volume is missing")
			require.ErrorContains(t, err, "/var/run/secrets/kubernetes.io/serviceaccount/token")
		})
	}
}

func TestInClusterNamespace(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "namespace")
		useNamespaceFile(t, path)

		ns, err := inClusterNamespace()
		require.Empty(t, ns)
		require.ErrorContains(t, err, "kubernetes namespace is missing")
		require.ErrorContains(t, err, path)
	})

	t.Run("empty", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "namespace")
		require.NoError(t, os.WriteFile(path, []byte(" \n"), 0o600))
		useNamespaceFile(t, path)

		ns, err := inClusterNamespace()
		require.Empty(t, ns)
		require.EqualError(t, err, "kubernetes namespace is missing: "+path+" is empty")
	})

	t.Run("named", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "namespace")
		require.NoError(t, os.WriteFile(path, []byte(" from-file \n"), 0o600))
		useNamespaceFile(t, path)

		ns, err := inClusterNamespace()
		require.NoError(t, err)
		require.Equal(t, "from-file", ns)
	})
}

func clearClusterEnv(t *testing.T) {
	t.Helper()
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	t.Setenv("POD_NAMESPACE", "")
	t.Setenv("KUBERNETES_NAMESPACE", "")
}

func useNamespaceFile(t *testing.T, path string) {
	t.Helper()

	previous := saNamespaceFile
	saNamespaceFile = path
	t.Cleanup(func() {
		saNamespaceFile = previous
	})
}

func useInClusterConfig(t *testing.T, cfg *rest.Config) {
	t.Helper()

	previous := loadInClusterConfig
	loadInClusterConfig = func() (*rest.Config, error) {
		return cfg, nil
	}
	t.Cleanup(func() {
		loadInClusterConfig = previous
	})
}

func kubeconfigYAML(namespace string) string {
	namespaceLine := ""
	if namespace != "" {
		namespaceLine = "\n    namespace: " + namespace
	}

	return `
apiVersion: v1
kind: Config
clusters:
- cluster:
    server: https://127.0.0.1:1
    insecure-skip-tls-verify: true
  name: fake
contexts:
- context:
    cluster: fake
    user: fake` + namespaceLine + `
  name: fake
current-context: fake
users:
- name: fake
  user:
    token: fake
`
}

func TestGetEmptyName(t *testing.T) {
	_, err := testEngine(t).Get(context.Background(), "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "empty")
}

func TestStartRejectsEmptyImageAndName(t *testing.T) {
	eng := testEngine(t)

	_, err := eng.Start(context.Background(), "", "worker-1")
	require.Error(t, err)
	require.Contains(t, err.Error(), "image is empty")

	_, err = eng.Start(context.Background(), "img:tag", "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "name is empty")
}

func TestStartRefusesAtTheCapAndAllowsAgainAfterRemove(t *testing.T) {
	eng := testEngine(t)
	t.Setenv(environment.ServicePodMaxRunning, "1")

	_, err := eng.Start(context.Background(), "img:tag", "worker-1")
	require.NoError(t, err)

	_, err = eng.Start(context.Background(), "img:tag", "worker-2")
	var capped *PodCapError
	require.ErrorAs(t, err, &capped)
	require.Equal(t, 1, capped.Limit)
	require.GreaterOrEqual(t, capped.Running, 1)

	_, err = eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "worker-2", metav1.GetOptions{},
	)
	require.True(t, apierrors.IsNotFound(err))

	require.NoError(t, eng.Remove(context.Background(), "worker-1"))
	_, err = eng.Start(context.Background(), "img:tag", "worker-2")
	require.NoError(t, err)
}

func TestStartIgnoresAFinishedServicePod(t *testing.T) {
	failed := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "dead",
			Namespace: testNamespace,
			Labels:    workerLabels("dead"),
		},
		Status: corev1.PodStatus{Phase: corev1.PodFailed},
	}
	eng := testEngine(t, failed)
	t.Setenv(environment.ServicePodMaxRunning, "1")

	_, err := eng.Start(context.Background(), "img:tag", "worker-1")
	require.NoError(t, err)
}

func TestStartRejectsABadPodCapBeforeCreating(t *testing.T) {
	eng := testEngine(t)
	t.Setenv(environment.ServicePodMaxRunning, "nope")

	_, err := eng.Start(context.Background(), "img:tag", "worker-1")
	require.ErrorContains(t, err, `SERVICE_POD_MAX_RUNNING="nope"`)

	_, err = eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "worker-1", metav1.GetOptions{},
	)
	require.True(t, apierrors.IsNotFound(err))
}

func TestCountRunningMatchesPodsThatOccupyASlot(t *testing.T) {
	running := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "up",
			Namespace: testNamespace,
			Labels:    workerLabels("up"),
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	pending := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "soon",
			Namespace: testNamespace,
			Labels:    workerLabels("soon"),
		},
		Status: corev1.PodStatus{Phase: corev1.PodPending},
	}
	done := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "done",
			Namespace: testNamespace,
			Labels:    workerLabels("done"),
		},
		Status: corev1.PodStatus{Phase: corev1.PodSucceeded},
	}
	eng := testEngine(t, running, pending, done)
	n, err := eng.(*engine).CountRunning(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2, n)
}

func TestStartDoesNotMountDockerSock(t *testing.T) {
	eng := testEngine(t)
	_, err := eng.Start(context.Background(), "lhjnilsson/strategy:local", "worker-1")
	require.NoError(t, err)

	pod, err := eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "worker-1", metav1.GetOptions{},
	)
	require.NoError(t, err)
	require.Empty(t, pod.Spec.Volumes)
	require.Empty(t, pod.Spec.Containers[0].VolumeMounts)
	require.NotNil(t, pod.Spec.AutomountServiceAccountToken)
	require.False(t, *pod.Spec.AutomountServiceAccountToken)

	for _, vol := range pod.Spec.Volumes {
		if vol.HostPath != nil {
			require.NotEqual(t, "/var/run/docker.sock", vol.HostPath.Path)
		}
	}
}

func TestStartSkipsInvalidHostname(t *testing.T) {
	eng := testEngine(t)
	_, err := eng.Start(context.Background(), "img:tag", "Not_Valid")
	require.NoError(t, err)

	pod, err := eng.(*engine).client.CoreV1().Pods(testNamespace).Get(
		context.Background(), "Not_Valid", metav1.GetOptions{},
	)
	require.NoError(t, err)
	require.Empty(t, pod.Spec.Hostname)
}

func TestGetConnectionStringErrorsWhenPodMissing(t *testing.T) {
	eng := testEngine(t)
	got, err := eng.Start(context.Background(), "img:tag", "worker-gone")
	require.NoError(t, err)
	require.NoError(t, got.Stop())

	_, err = got.GetConnectionString()
	require.Error(t, err)
	require.Contains(t, err.Error(), "error getting pod")

	_, err = got.GetStatus()
	require.Error(t, err)
}

func TestStopAllWithNoServicePods(t *testing.T) {
	eng := testEngine(t)
	require.NoError(t, eng.StopAll(context.Background(), true))
}

func TestGetMissingPodByExactName(t *testing.T) {
	eng := testEngine(t)
	_, err := eng.Get(context.Background(), "no-such-pod")
	require.Error(t, err)
	require.Contains(t, err.Error(), `workload "no-such-pod" not found`)
}

func ziplinePod(name, ip string, ready, terminating bool) corev1.Pod {
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
			Labels:    map[string]string{LabelAppName: "zipline"},
		},
		Status: corev1.PodStatus{Phase: corev1.PodPending, PodIP: ip},
	}
	if ready {
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{
			Type:   corev1.PodReady,
			Status: corev1.ConditionTrue,
		}}
	}
	if terminating {
		deleted := metav1.Now()
		pod.DeletionTimestamp = &deleted
	}
	return pod
}

func TestPickPodSkipsTerminatingPods(t *testing.T) {
	cases := []struct {
		name string
		pods []corev1.Pod
		want string
	}{
		{
			name: "terminating ready pod listed first loses to the new ready pod",
			pods: []corev1.Pod{
				ziplinePod("zipline-old", "10.42.0.39", true, true),
				ziplinePod("zipline-new", "10.42.0.41", true, false),
			},
			want: "zipline-new",
		},
		{
			name: "terminating ready pod loses to a new pod that is still starting",
			pods: []corev1.Pod{
				ziplinePod("zipline-old", "10.42.0.39", true, true),
				ziplinePod("zipline-new", "", false, false),
			},
			want: "zipline-new",
		},
		{
			name: "ready pod wins over a starting pod",
			pods: []corev1.Pod{
				ziplinePod("zipline-starting", "", false, false),
				ziplinePod("zipline-ready", "10.42.0.41", true, false),
			},
			want: "zipline-ready",
		},
		{
			name: "only a terminating pod is left",
			pods: []corev1.Pod{
				ziplinePod("zipline-old", "10.42.0.39", true, true),
			},
			want: "zipline-old",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, pickPod(tc.pods).Name)
		})
	}
}

func TestGetByLabelSkipsTerminatingZiplinePod(t *testing.T) {
	old := ziplinePod("zipline-a-old", "10.42.0.39", true, true)
	current := ziplinePod("zipline-b-new", "10.42.0.41", true, false)

	eng := testEngine(t, &old, &current)
	got, err := eng.Get(context.Background(), "zipline")
	require.NoError(t, err)

	ip, err := got.GetIpAddress()
	require.NoError(t, err)
	require.Equal(t, "10.42.0.41", ip)
}

func TestServicePodNamesListsAServicePodThatHasAlreadyFailed(t *testing.T) {
	other := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "zipline",
			Namespace: testNamespace,
			Labels:    map[string]string{LabelPlatform: LabelPlatformValue, LabelAppName: "zipline"},
		},
	}
	eng := testEngine(t, other)
	_, err := eng.Start(context.Background(), "img:tag", "worker-1")
	require.NoError(t, err)
	setPodStatus(t, eng, "worker-1", corev1.PodStatus{Phase: corev1.PodFailed})

	names, err := eng.(ServicePodPresence).ServicePodNames(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{"worker-1"}, names)
}

func TestServicePodNamesFailsWhenTheListDoesNotFinish(t *testing.T) {
	eng := testEngine(t)
	client := eng.(*engine).client.(*fake.Clientset)
	var pages int
	client.PrependReactor("list", "pods", func(ktesting.Action) (bool, runtime.Object, error) {
		pages++
		return true, &corev1.PodList{ListMeta: metav1.ListMeta{Continue: "more"}}, nil
	})

	names, err := eng.(ServicePodPresence).ServicePodNames(context.Background())
	require.Nil(t, names)
	require.EqualError(t, err, "service pod list did not finish")
	require.Equal(t, servicePodListPages, pages)
}

func TestServicePodNamesReturnsTheListError(t *testing.T) {
	eng := testEngine(t)
	client := eng.(*engine).client.(*fake.Clientset)
	client.PrependReactor("list", "pods", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("api down")
	})

	names, err := eng.(ServicePodPresence).ServicePodNames(context.Background())
	require.Nil(t, names)
	require.ErrorContains(t, err, "api down")
}

package aggregate

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"testing"
)

func TestFailedPodCleanupEligibilityAndTerminatingState(t *testing.T) {
	for _, name := range []string{"crash-loop", "image-pull", "init-failure", "failed", "ready", "recovered-oom", "starting", "completed", "terminating"} {
		t.Run(name, func(t *testing.T) {
			p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "instance", UID: "original-uid"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app"}}}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
			waiting := func(reason string) corev1.ContainerStatus {
				return corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}}
			}
			want := false
			switch name {
			case "crash-loop":
				p.Status.ContainerStatuses = []corev1.ContainerStatus{waiting("CrashLoopBackOff")}
				want = true
			case "image-pull":
				p.Status.Phase = corev1.PodPending
				p.Status.ContainerStatuses = []corev1.ContainerStatus{waiting("ImagePullBackOff")}
				want = true
			case "init-failure":
				p.Status.Phase = corev1.PodPending
				p.Status.InitContainerStatuses = []corev1.ContainerStatus{waiting("CrashLoopBackOff")}
				want = true
			case "failed":
				p.Status.Phase = corev1.PodFailed
				p.Status.Reason = "Evicted"
				want = true
			case "ready", "recovered-oom":
				p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
				p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "app", Ready: true, RestartCount: 2, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}, LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137}}}}
			case "starting":
				p.Status.Phase = corev1.PodPending
			case "completed":
				p.Status.Phase = corev1.PodSucceeded
			case "terminating":
				now := metav1.Now()
				p.DeletionTimestamp = &now
				p.Status.ContainerStatuses = []corev1.ContainerStatus{waiting("CrashLoopBackOff")}
			}
			s := SummarizePod(p, 0, 0)
			if s.Deletable != want || s.UID != "original-uid" {
				t.Fatalf("wrong eligibility: %+v", s)
			}
			if name == "terminating" && (!s.Deleting || s.StatusText != "Terminating" || s.Severity != SevWarning) {
				t.Fatalf("stale failure after delete: %+v", s)
			}
			if s.Restartable != (name != "terminating" && name != "completed") {
				t.Fatalf("wrong restart eligibility: %+v", s)
			}
		})
	}
}

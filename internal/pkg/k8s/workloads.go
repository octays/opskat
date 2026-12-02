package k8s

import (
	"context"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// WorkloadKind 是 GetNamespaceWorkloads 支持的工作负载类别。这是查询维度
// （与 API server 的资源语义一致），不是资产类型分发——四类共用同一列表形态。
const (
	KindJob         = "jobs"
	KindCronJob     = "cronjobs"
	KindDaemonSet   = "daemonsets"
	KindStatefulSet = "statefulsets"
)

// WorkloadListItem 是 Job/CronJob/DaemonSet/StatefulSet 的统一列表形态：
// Ready 是 "当前/期望" 副本（Job 为 "成功/期望" completions，DaemonSet 为
// "就绪/期望" 调度数），Detail 承载类别特有信息（CronJob 的 schedule、
// Job 的运行/失败数）。层级关系按 ownerReferences 还原：CronJob 展开是它
// 创建的 Job（Jobs），Job/DaemonSet/StatefulSet 展开是它直接控制的 Pod
// （Pods）——ownerReference 比 selector 准：无 selector 的 Job 不会丢 Pod，
// 同标签的无关 Pod 也不会被误吸进来。
type WorkloadListItem struct {
	Kind      string        `json:"kind"`
	Name      string        `json:"name"`
	Namespace string        `json:"namespace"`
	Ready     string        `json:"ready"`
	Detail    string        `json:"detail,omitempty"`
	Age       string        `json:"age"`
	Pods      []PodListItem `json:"pods,omitempty"`
	// Jobs 是该 CronJob 创建的 Job（仅 CronJob 有）：树状展开的中间层。
	Jobs []WorkloadListItem `json:"jobs,omitempty"`
	// OwnerName/OwnerKind 是 controller ownerReference（Job→CronJob）。
	OwnerName string `json:"owner_name,omitempty"`
	OwnerKind string `json:"owner_kind,omitempty"`
}

// GetNamespaceWorkloads 列出命名空间内指定类别的工作负载。kind 取
// KindJob/KindCronJob/KindDaemonSet/KindStatefulSet；带 selector 的类别
// 顺带拉取命名空间 Pod 列表匹配（与 Deployment 列表同一策略）。
func GetNamespaceWorkloads(ctx context.Context, kubeconfig, namespace, kind string, opts ...ClientOption) ([]WorkloadListItem, error) {
	clientset, err := buildClient(kubeconfig, opts...)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	switch kind {
	case KindJob:
		return listJobs(ctx, clientset, namespace, now)
	case KindCronJob:
		return listCronJobs(ctx, clientset, namespace, now)
	case KindDaemonSet:
		return listDaemonSets(ctx, clientset, namespace, now)
	case KindStatefulSet:
		return listStatefulSets(ctx, clientset, namespace, now)
	default:
		return nil, fmt.Errorf("unknown workload kind %q", kind)
	}
}

// controlledBy 报告对象是否被指定 kind/name 的控制器持有（controller=true 的
// ownerReference）。这是 K8s 资源属主关系的权威来源。
func controlledBy(refs []metav1.OwnerReference, kind, name string) bool {
	for _, ref := range refs {
		if ref.Controller != nil && *ref.Controller && ref.Kind == kind && ref.Name == name {
			return true
		}
	}
	return false
}

// controllerRef 返回 controller ownerReference 的 (kind, name)。
func controllerRef(refs []metav1.OwnerReference) (kind, name string) {
	for _, ref := range refs {
		if ref.Controller != nil && *ref.Controller {
			return ref.Kind, ref.Name
		}
	}
	return "", ""
}

// podsOfOwner 拉一次命名空间 Pod 列表，返回被 kind/name 控制器直接持有的 Pod。
// Pod 列表拉不到时返回 nil——宁可少展示，不让工作负载列表整体失败。
func podsOfOwner(ctx context.Context, clientset *kubernetes.Clientset, namespace, kind, name string, now time.Time) []PodListItem {
	pods, err := clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil
	}
	matched := make([]PodListItem, 0)
	for _, pod := range pods.Items {
		if controlledBy(pod.OwnerReferences, kind, name) {
			matched = append(matched, podListItem(pod, now))
		}
	}
	return matched
}

func listJobs(ctx context.Context, clientset *kubernetes.Clientset, namespace string, now time.Time) ([]WorkloadListItem, error) {
	jobList, err := clientset.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	result := make([]WorkloadListItem, 0, len(jobList.Items))
	for _, job := range jobList.Items {
		desired := int32(1)
		if job.Spec.Completions != nil {
			desired = *job.Spec.Completions
		}
		detail := ""
		switch {
		case job.Status.Failed > 0:
			detail = fmt.Sprintf("failed=%d", job.Status.Failed)
		case job.Status.Active > 0:
			detail = fmt.Sprintf("running=%d", job.Status.Active)
		}
		ownerKind, ownerName := controllerRef(job.OwnerReferences)
		result = append(result, WorkloadListItem{
			Kind: "Job", Name: job.Name, Namespace: job.Namespace,
			Ready: fmt.Sprintf("%d/%d", job.Status.Succeeded, desired), Detail: detail,
			Age:       fmtDuration(now.Sub(job.CreationTimestamp.Time)),
			Pods:      podsOfOwner(ctx, clientset, namespace, "Job", job.Name, now),
			OwnerKind: ownerKind, OwnerName: ownerName,
		})
	}
	return result, nil
}

func listCronJobs(ctx context.Context, clientset *kubernetes.Clientset, namespace string, now time.Time) ([]WorkloadListItem, error) {
	cronList, err := clientset.BatchV1().CronJobs(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list cronjobs: %w", err)
	}
	// Job 子层按 ownerReference 还原（CronJob 没有 pod selector，selector 在这里
	// 不可用）；CronJob 展开即它创建的 Job，Job 再展开是 Pod——三层树。
	jobs, err := listJobs(ctx, clientset, namespace, now)
	if err != nil {
		return nil, err
	}
	result := make([]WorkloadListItem, 0, len(cronList.Items))
	for _, cron := range cronList.Items {
		suspended := ""
		if cron.Spec.Suspend != nil && *cron.Spec.Suspend {
			suspended = " (suspended)"
		}
		last := ""
		if cron.Status.LastScheduleTime != nil {
			last = fmtDuration(now.Sub(cron.Status.LastScheduleTime.Time))
		}
		owned := make([]WorkloadListItem, 0)
		for _, job := range jobs {
			if job.OwnerKind == "CronJob" && job.OwnerName == cron.Name {
				owned = append(owned, job)
			}
		}
		result = append(result, WorkloadListItem{
			Kind: "CronJob", Name: cron.Name, Namespace: cron.Namespace,
			Ready:  fmt.Sprintf("%d job", len(owned)),
			Detail: fmt.Sprintf("%s%s · last %s", cron.Spec.Schedule, suspended, last),
			Age:    fmtDuration(now.Sub(cron.CreationTimestamp.Time)),
			Jobs:   owned,
		})
	}
	return result, nil
}

func listDaemonSets(ctx context.Context, clientset *kubernetes.Clientset, namespace string, now time.Time) ([]WorkloadListItem, error) {
	dsList, err := clientset.AppsV1().DaemonSets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list daemonsets: %w", err)
	}
	result := make([]WorkloadListItem, 0, len(dsList.Items))
	for _, ds := range dsList.Items {
		result = append(result, WorkloadListItem{
			Kind: "DaemonSet", Name: ds.Name, Namespace: ds.Namespace,
			Ready: fmt.Sprintf("%d/%d", ds.Status.NumberReady, ds.Status.DesiredNumberScheduled),
			Age:   fmtDuration(now.Sub(ds.CreationTimestamp.Time)),
			Pods:  podsOfOwner(ctx, clientset, namespace, "DaemonSet", ds.Name, now),
		})
	}
	return result, nil
}

func listStatefulSets(ctx context.Context, clientset *kubernetes.Clientset, namespace string, now time.Time) ([]WorkloadListItem, error) {
	stsList, err := clientset.AppsV1().StatefulSets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list statefulsets: %w", err)
	}
	result := make([]WorkloadListItem, 0, len(stsList.Items))
	for _, sts := range stsList.Items {
		desired := int32(0)
		if sts.Spec.Replicas != nil {
			desired = *sts.Spec.Replicas
		}
		result = append(result, WorkloadListItem{
			Kind: "StatefulSet", Name: sts.Name, Namespace: sts.Namespace,
			Ready: fmt.Sprintf("%d/%d", sts.Status.ReadyReplicas, desired),
			Age:   fmtDuration(now.Sub(sts.CreationTimestamp.Time)),
			Pods:  podsOfOwner(ctx, clientset, namespace, "StatefulSet", sts.Name, now),
		})
	}
	return result, nil
}

// RestartWorkload 对 Deployment/DaemonSet/StatefulSet 做 rollout restart
// （kubectl 同款：给 spec.template 打 kubectl.kubernetes.io/restartedAt 注解，
// 触发滚动重启）。Job/CronJob 没有 template 滚动语义，返回错误。
func RestartWorkload(ctx context.Context, kubeconfig, namespace, kind, name string, opts ...ClientOption) error {
	clientset, err := buildClient(kubeconfig, opts...)
	if err != nil {
		return err
	}
	patch := []byte(`{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":"` +
		time.Now().Format(time.RFC3339) + `"}}}}}`)
	patchOpts := metav1.PatchOptions{}
	switch kind {
	case KindDaemonSet:
		_, err = clientset.AppsV1().DaemonSets(namespace).Patch(ctx, name, k8stypes.StrategicMergePatchType, patch, patchOpts)
	case KindStatefulSet:
		_, err = clientset.AppsV1().StatefulSets(namespace).Patch(ctx, name, k8stypes.StrategicMergePatchType, patch, patchOpts)
	case "deployments":
		_, err = clientset.AppsV1().Deployments(namespace).Patch(ctx, name, k8stypes.StrategicMergePatchType, patch, patchOpts)
	default:
		return fmt.Errorf("rollout restart not supported for kind %q", kind)
	}
	if err != nil {
		return fmt.Errorf("restart %s %s: %w", kind, name, err)
	}
	return nil
}

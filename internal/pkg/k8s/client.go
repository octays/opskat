package k8s

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/yaml"

	"github.com/octays/opskat/internal/pkg/netdial"
)

type NodeInfo struct {
	Name    string   `json:"name"`
	Status  string   `json:"status"`
	Roles   []string `json:"roles"`
	Version string   `json:"version"`
	CPU     string   `json:"cpu"`
	Memory  string   `json:"memory"`
	OS      string   `json:"os"`
	Arch    string   `json:"arch"`
}

type NamespaceInfo struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type ClusterInfo struct {
	Version    string          `json:"version"`
	Platform   string          `json:"platform"`
	Nodes      []NodeInfo      `json:"nodes"`
	Namespaces []NamespaceInfo `json:"namespaces"`
	// Restricted 是被 RBAC 拒绝的资源（"nodes"、"namespaces"…）：受限身份
	// （最小权限 ServiceAccount 等）不该让整个集群页 403 报死，能看多少看多少。
	Restricted []string `json:"restricted,omitempty"`
}

type ClientOption func(*clientOptions)

type clientOptions struct {
	dial           func(ctx context.Context, network, address string) (net.Conn, error)
	contextName    string
	timeout        *time.Duration
	namespaceHints []string
}

func WithDial(dial func(ctx context.Context, network, address string) (net.Conn, error)) ClientOption {
	return func(opts *clientOptions) {
		opts.dial = dial
	}
}

func WithContext(contextName string) ClientOption {
	return func(opts *clientOptions) {
		opts.contextName = contextName
	}
}

func WithTimeout(timeout time.Duration) ClientOption {
	return func(opts *clientOptions) {
		opts.timeout = &timeout
	}
}

// WithNamespaceHint 追加一个命名空间候选：集群级 list namespaces 被 RBAC 拒绝时，
// GetClusterInfo 用这些候选（外加 kubeconfig context / SA token 自带的命名空间）
// 逐个经 SelfSubjectAccessReview 验证，把有权限的展示出来。
func WithNamespaceHint(namespace string) ClientOption {
	return func(opts *clientOptions) {
		if namespace != "" {
			opts.namespaceHints = append(opts.namespaceHints, namespace)
		}
	}
}

func GetClusterInfo(ctx context.Context, kubeconfig string, opts ...ClientOption) (*ClusterInfo, error) {
	config, err := buildRestConfig(kubeconfig, opts...)
	if err != nil {
		return nil, err
	}
	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("create k8s clientset: %w", err)
	}

	// Nodes/Namespaces 初始化为空切片：受限 RBAC（403 降级）或空集群时序列化成
	// [] 而不是 null——前端直接读 .length/.map，null 会让集群页抛错。
	info := &ClusterInfo{Nodes: []NodeInfo{}, Namespaces: []NamespaceInfo{}}

	serverVersion, err := clientset.Discovery().ServerVersion()
	if err != nil {
		return nil, fmt.Errorf("get server version: %w", err)
	}
	info.Version = serverVersion.GitVersion
	info.Platform = serverVersion.Platform

	nodeList, err := clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		if note, degraded := restrictedNote("nodes", err); degraded {
			info.Restricted = append(info.Restricted, note)
		} else {
			return nil, fmt.Errorf("list nodes: %w", err)
		}
	}
	for _, node := range nodeList.Items {
		ni := NodeInfo{
			Name:    node.Name,
			Version: node.Status.NodeInfo.KubeletVersion,
			OS:      node.Status.NodeInfo.OperatingSystem,
			Arch:    node.Status.NodeInfo.Architecture,
			CPU:     node.Status.Capacity.Cpu().String(),
			Memory:  node.Status.Capacity.Memory().String(),
		}
		for _, cond := range node.Status.Conditions {
			if cond.Type == "Ready" {
				ni.Status = string(cond.Status)
			}
		}
		ni.Roles = getNodeRoles(&node)
		info.Nodes = append(info.Nodes, ni)
	}

	nsList, err := clientset.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err != nil {
		if note, degraded := restrictedNote("namespaces", err); degraded {
			info.Restricted = append(info.Restricted, note)
			// 集群级 list 被拒 ≠ 没有任何命名空间权限。Rancher 集群优先走
			// steve API（按权限过滤的命名空间列表，能真正枚举）；否则以
			// context / token / 提示 / 固有命名空间为候选逐个验证。
			info.Namespaces = append(info.Namespaces, rancherNamespaces(ctx, config)...)
			if len(info.Namespaces) == 0 {
				for _, ns := range namespaceCandidates(kubeconfig, opts...) {
					if canUseNamespace(ctx, clientset, ns) {
						info.Namespaces = append(info.Namespaces, NamespaceInfo{Name: ns})
					}
				}
			}
		} else {
			return nil, fmt.Errorf("list namespaces: %w", err)
		}
	}
	for _, ns := range nsList.Items {
		info.Namespaces = append(info.Namespaces, NamespaceInfo{
			Name:   ns.Name,
			Status: string(ns.Status.Phase),
		})
	}

	return info, nil
}

// rancherNamespaces 经 Rancher 的 steve API 枚举当前身份可见的命名空间。
// Rancher 生成的 kubeconfig server 形如 https://<host>/k8s/clusters/<clusterID>，
// 同一凭据可访问 https://<host>/v3/clusters/<clusterID>/namespaces——该列表按
// Rancher 权限过滤，正是「list namespaces 被拒」身份的自动发现来源。非
// Rancher（路径不匹配）或调用失败时返回 nil，调用方走候选验证路径。
func rancherNamespaces(ctx context.Context, config *rest.Config) []NamespaceInfo {
	clusterID, ok := rancherClusterID(config.Host)
	if !ok {
		return nil
	}
	base, err := url.Parse(config.Host)
	if err != nil {
		return nil
	}
	base.Path = "/v3/clusters/" + clusterID + "/namespaces"
	base.RawQuery = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil {
		return nil
	}
	// 认证沿用 kubeconfig：Bearer token / Basic。证书认证经 TLS 层生效。
	if config.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+config.BearerToken)
	} else if config.Username != "" {
		req.SetBasicAuth(config.Username, config.Password)
	}
	client, err := rest.HTTPClientFor(config)
	if err != nil {
		return nil
	}
	if config.Timeout > 0 {
		client.Timeout = config.Timeout
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var collection struct {
		Data []struct {
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&collection); err != nil {
		return nil
	}
	namespaces := make([]NamespaceInfo, 0, len(collection.Data))
	for _, ns := range collection.Data {
		if ns.Name == "" {
			continue
		}
		status := ns.State
		if status != "" {
			// active → Active，与 K8s Namespace phase 对齐
			status = strings.ToUpper(status[:1]) + status[1:]
		}
		namespaces = append(namespaces, NamespaceInfo{Name: ns.Name, Status: status})
	}
	return namespaces
}

// rancherClusterID 从 server URL 解出 Rancher 下游代理的集群 ID
// （https://host/k8s/clusters/c-xxxx 形式）；不匹配返回 false。
func rancherClusterID(server string) (string, bool) {
	u, err := url.Parse(server)
	if err != nil {
		return "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) == 3 && parts[0] == "k8s" && parts[1] == "clusters" && parts[2] != "" {
		return parts[2], true
	}
	return "", false
}

// commonNamespaceProbes 是 list 被拒且无其它线索时的兜底候选：集群默认固有
// 的命名空间。候选仍要经 canUseNamespace 验证，身份对其无权限就不会出现。
var commonNamespaceProbes = []string{"default", "kube-system", "kube-public", "kube-node-lease"}

// namespaceCandidates 汇总命名空间候选（去重、保序）：kubeconfig 全部 context
// 的命名空间（当前 context 优先，其余按名排序——平台常按命名空间生成多个
// context）、当前用户 SA token（JWT）里的命名空间、调用方提示（资产配置）、
// 集群固有命名空间探测。
func namespaceCandidates(kubeconfig string, opts ...ClientOption) []string {
	clientOpts := &clientOptions{}
	for _, opt := range opts {
		opt(clientOpts)
	}
	cfg, err := clientcmd.Load([]byte(kubeconfig))
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var candidates []string
	add := func(ns string) {
		if ns == "" || seen[ns] {
			return
		}
		seen[ns] = true
		candidates = append(candidates, ns)
	}
	currentContext := cfg.CurrentContext
	if clientOpts.contextName != "" {
		currentContext = clientOpts.contextName
	}
	// 直接读 context 对象：clientcmd 的 Namespace() 在未配置时回填 "default"，
	// 且 v0.37 起 explicit 标记只反映 overrides——回填值不是权限线索，不能要。
	if ctx := cfg.Contexts[currentContext]; ctx != nil {
		add(ctx.Namespace)
		if auth := cfg.AuthInfos[ctx.AuthInfo]; auth != nil {
			add(jwtServiceAccountNamespace(auth.Token))
		}
	}
	otherContexts := make([]string, 0, len(cfg.Contexts))
	for name := range cfg.Contexts {
		if name != currentContext {
			otherContexts = append(otherContexts, name)
		}
	}
	sort.Strings(otherContexts)
	for _, name := range otherContexts {
		add(cfg.Contexts[name].Namespace)
	}
	for _, ns := range clientOpts.namespaceHints {
		add(ns)
	}
	candidates = append(candidates, commonNamespaceProbes...)
	return candidates
}

// jwtServiceAccountNamespace 从 bearer token（JWT 载荷，不做签名校验——只当
// 线索，随后仍经验证）解出 ServiceAccount 所在命名空间。
func jwtServiceAccountNamespace(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Kubernetes struct {
			ServiceAccount struct {
				Namespace string `json:"namespace"`
			} `json:"serviceaccount"`
		} `json:"kubernetes.io"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	return claims.Kubernetes.ServiceAccount.Namespace
}

// canUseNamespace 判断当前身份在命名空间里是否有任何资源权限。首选
// SelfSubjectRulesReview：返回该 ns 的全部授权规则（system:basic-user 对所有
// 认证身份开放），规则非空即有权限——SSAR 只能查单一 verb/resource 组合，
// 身份仅被授予 pods 之外的资源（如只有 deployments）时会被误杀。SSRR 不可用
// （个别鉴权实现不支持）时退回 SSAR(list pods)；两者都失败不排除候选——
// 验证不了 ≠ 没权限，宁可展示让用户试。
func canUseNamespace(ctx context.Context, clientset *kubernetes.Clientset, namespace string) bool {
	rules, err := clientset.AuthorizationV1().SelfSubjectRulesReviews().Create(ctx, &authorizationv1.SelfSubjectRulesReview{
		Spec: authorizationv1.SelfSubjectRulesReviewSpec{Namespace: namespace},
	}, metav1.CreateOptions{})
	if err == nil {
		return len(rules.Status.ResourceRules) > 0
	}
	return canListPods(ctx, clientset, namespace)
}

// canListPods 经 SelfSubjectAccessReview 验证当前身份能否在 namespace 里 list
// pods——SSRR 不可用时的退路。失败时同样不排除候选。
func canListPods(ctx context.Context, clientset *kubernetes.Clientset, namespace string) bool {
	review, err := clientset.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authorizationv1.SelfSubjectAccessReview{
		Spec: authorizationv1.SelfSubjectAccessReviewSpec{
			ResourceAttributes: &authorizationv1.ResourceAttributes{Namespace: namespace, Verb: "list", Resource: "pods"},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		return true
	}
	return review.Status.Allowed
}

func buildClient(kubeconfig string, opts ...ClientOption) (*kubernetes.Clientset, error) {
	config, err := buildRestConfig(kubeconfig, opts...)
	if err != nil {
		return nil, err
	}

	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("create k8s clientset: %w", err)
	}
	return clientset, nil
}

// buildRestConfig 从 kubeconfig 与 ClientOption 构造 rest.Config（拨号/上下文/
// 超时在此统一应用）；exec 等需要裸 Config 的路径与 clientset 共用。
func buildRestConfig(kubeconfig string, opts ...ClientOption) (*rest.Config, error) {
	var config *rest.Config
	var err error
	clientOpts := &clientOptions{}
	for _, opt := range opts {
		opt(clientOpts)
	}

	if kubeconfig == "" {
		return nil, fmt.Errorf("kubeconfig is required")
	}
	clientCfg, err := clientcmd.Load([]byte(kubeconfig))
	if err != nil {
		return nil, fmt.Errorf("parse kubeconfig: %w", err)
	}
	overrides := &clientcmd.ConfigOverrides{}
	if clientOpts.contextName != "" {
		overrides.CurrentContext = clientOpts.contextName
	}
	config, err = clientcmd.NewDefaultClientConfig(*clientCfg, overrides).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("build rest config from kubeconfig: %w", err)
	}
	if clientOpts.timeout != nil {
		config.Timeout = *clientOpts.timeout
	} else {
		config.Timeout = 30 * time.Second
	}
	// 线格式统一 JSON：写请求（SSAR/Patch 等）不经 protobuf 协商，行为确定，
	// 对真实集群完全等价（kube API 对两者同权支持）。
	config.ContentType = "application/json"
	if clientOpts.dial != nil {
		config.Dial = clientOpts.dial
		config.Proxy = func(*http.Request) (*url.URL, error) {
			return nil, nil
		}
	} else if netdial.IsLocalAddr(config.Host) {
		// 直连 .local 集群才换统一拨号器(参数与 client-go 默认一致,环境变量代理照常生效);
		// 设置 Dial 会让 client-go 不再缓存 transport,其余直连保持默认。
		config.Dial = netdial.Default().DialContext
	}

	return config, nil
}

type PodListItem struct {
	Name         string `json:"name"`
	Namespace    string `json:"namespace"`
	Status       string `json:"status"`
	NodeName     string `json:"node_name"`
	PodIP        string `json:"pod_ip"`
	Age          string `json:"age"`
	Ready        string `json:"ready"`
	RestartCount int32  `json:"restart_count"`
}

type DeploymentListItem struct {
	Name      string        `json:"name"`
	Namespace string        `json:"namespace"`
	Ready     string        `json:"ready"`
	UpToDate  int32         `json:"up_to_date"`
	Available int32         `json:"available"`
	Age       string        `json:"age"`
	Pods      []PodListItem `json:"pods"`
}

type ServicePortItem struct {
	Name       string `json:"name"`
	Port       int32  `json:"port"`
	TargetPort string `json:"target_port"`
	NodePort   int32  `json:"node_port"`
	Protocol   string `json:"protocol"`
}

type ServiceListItem struct {
	Name      string            `json:"name"`
	Namespace string            `json:"namespace"`
	Type      string            `json:"type"`
	ClusterIP string            `json:"cluster_ip"`
	Ports     []ServicePortItem `json:"ports"`
	Age       string            `json:"age"`
}

type ConfigMapListItem struct {
	Name      string            `json:"name"`
	Namespace string            `json:"namespace"`
	Data      map[string]string `json:"data"`
	Age       string            `json:"age"`
}

type SecretListItem struct {
	Name      string            `json:"name"`
	Namespace string            `json:"namespace"`
	Type      string            `json:"type"`
	Data      map[string]string `json:"data"`
	Age       string            `json:"age"`
}

type ContainerDetail struct {
	Name         string `json:"name"`
	Image        string `json:"image"`
	State        string `json:"state"`
	Ready        bool   `json:"ready"`
	RestartCount int32  `json:"restart_count"`
}

type ConditionDetail struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type EventDetail struct {
	Type      string `json:"type"`
	Reason    string `json:"reason"`
	Message   string `json:"message"`
	FirstTime string `json:"first_time"`
	LastTime  string `json:"last_time"`
	Count     int32  `json:"count"`
}

type PodDetail struct {
	Name         string            `json:"name"`
	Namespace    string            `json:"namespace"`
	Status       string            `json:"status"`
	NodeName     string            `json:"node_name"`
	PodIP        string            `json:"pod_ip"`
	HostIP       string            `json:"host_ip"`
	CreationTime string            `json:"creation_time"`
	Age          string            `json:"age"`
	Ready        string            `json:"ready"`
	RestartCount int32             `json:"restart_count"`
	QosClass     string            `json:"qos_class"`
	Containers   []ContainerDetail `json:"containers"`
	Conditions   []ConditionDetail `json:"conditions"`
	Events       []EventDetail     `json:"events"`
	// EventsRestricted 表示 events 被 RBAC 拒绝（区别于"无事件"）。
	EventsRestricted bool              `json:"events_restricted,omitempty"`
	Labels           map[string]string `json:"labels"`
	Annotations      map[string]string `json:"annotations"`
	YAML             string            `json:"yaml"`
}

type NamespaceResources struct {
	Namespace       string `json:"namespace"`
	Pods            int    `json:"pods"`
	Deployments     int    `json:"deployments"`
	Services        int    `json:"services"`
	ConfigMaps      int    `json:"config_maps"`
	Secrets         int    `json:"secrets"`
	PVCs            int    `json:"pvcs"`
	ServiceAccounts int    `json:"service_accounts"`
	Jobs            int    `json:"jobs"`
	CronJobs        int    `json:"cronjobs"`
	DaemonSets      int    `json:"daemonsets"`
	StatefulSets    int    `json:"statefulsets"`
	// Restricted 同 ClusterInfo：按资源类型降级，计数保持 0 不可信时看这里。
	Restricted []string `json:"restricted,omitempty"`
}

func GetNamespaceResources(ctx context.Context, kubeconfig, namespace string, opts ...ClientOption) (*NamespaceResources, error) {
	clientset, err := buildClient(kubeconfig, opts...)
	if err != nil {
		return nil, err
	}

	res := &NamespaceResources{Namespace: namespace}

	podList, err := clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		if note, degraded := restrictedNote("pods", err); degraded {
			res.Restricted = append(res.Restricted, note)
		} else {
			return nil, fmt.Errorf("list pods: %w", err)
		}
	} else {
		res.Pods = len(podList.Items)
	}

	deployList, err := clientset.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		if note, degraded := restrictedNote("deployments", err); degraded {
			res.Restricted = append(res.Restricted, note)
		} else {
			return nil, fmt.Errorf("list deployments: %w", err)
		}
	} else {
		res.Deployments = len(deployList.Items)
	}

	svcList, err := clientset.CoreV1().Services(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		if note, degraded := restrictedNote("services", err); degraded {
			res.Restricted = append(res.Restricted, note)
		} else {
			return nil, fmt.Errorf("list services: %w", err)
		}
	} else {
		res.Services = len(svcList.Items)
	}

	cmList, err := clientset.CoreV1().ConfigMaps(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		if note, degraded := restrictedNote("configmaps", err); degraded {
			res.Restricted = append(res.Restricted, note)
		} else {
			return nil, fmt.Errorf("list configmaps: %w", err)
		}
	} else {
		res.ConfigMaps = len(cmList.Items)
	}

	secretList, err := clientset.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		if note, degraded := restrictedNote("secrets", err); degraded {
			res.Restricted = append(res.Restricted, note)
		} else {
			return nil, fmt.Errorf("list secrets: %w", err)
		}
	} else {
		res.Secrets = len(secretList.Items)
	}

	pvcList, err := clientset.CoreV1().PersistentVolumeClaims(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		if note, degraded := restrictedNote("pvcs", err); degraded {
			res.Restricted = append(res.Restricted, note)
		} else {
			return nil, fmt.Errorf("list pvcs: %w", err)
		}
	} else {
		res.PVCs = len(pvcList.Items)
	}

	saList, err := clientset.CoreV1().ServiceAccounts(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		if note, degraded := restrictedNote("serviceaccounts", err); degraded {
			res.Restricted = append(res.Restricted, note)
		} else {
			return nil, fmt.Errorf("list serviceaccounts: %w", err)
		}
	} else {
		res.ServiceAccounts = len(saList.Items)
	}

	if jobList, err := clientset.BatchV1().Jobs(namespace).List(ctx, metav1.ListOptions{}); err == nil {
		res.Jobs = len(jobList.Items)
	} else if note, degraded := restrictedNote("jobs", err); degraded {
		res.Restricted = append(res.Restricted, note)
	} else {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	if cronList, err := clientset.BatchV1().CronJobs(namespace).List(ctx, metav1.ListOptions{}); err == nil {
		res.CronJobs = len(cronList.Items)
	} else if note, degraded := restrictedNote("cronjobs", err); degraded {
		res.Restricted = append(res.Restricted, note)
	} else {
		return nil, fmt.Errorf("list cronjobs: %w", err)
	}
	if dsList, err := clientset.AppsV1().DaemonSets(namespace).List(ctx, metav1.ListOptions{}); err == nil {
		res.DaemonSets = len(dsList.Items)
	} else if note, degraded := restrictedNote("daemonsets", err); degraded {
		res.Restricted = append(res.Restricted, note)
	} else {
		return nil, fmt.Errorf("list daemonsets: %w", err)
	}
	if stsList, err := clientset.AppsV1().StatefulSets(namespace).List(ctx, metav1.ListOptions{}); err == nil {
		res.StatefulSets = len(stsList.Items)
	} else if note, degraded := restrictedNote("statefulsets", err); degraded {
		res.Restricted = append(res.Restricted, note)
	} else {
		return nil, fmt.Errorf("list statefulsets: %w", err)
	}

	return res, nil
}

// restrictedNote 把 RBAC 拒绝（Forbidden/Unauthorized）翻译成降级说明；其它错误
// 返回 false 由调用方按原逻辑报错。受限身份（最小权限 ServiceAccount）只该少看
// 几类资源，不该把整个集群页报死。
func restrictedNote(resource string, err error) (string, bool) {
	if err == nil {
		return "", false
	}
	if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
		return resource, true
	}
	return "", false
}

func getNodeRoles(node *corev1.Node) []string {
	roles := []string{}
	for label := range node.Labels {
		if label == "node-role.kubernetes.io/control-plane" || label == "node-role.kubernetes.io/master" {
			roles = append(roles, "control-plane")
		}
	}
	if len(roles) == 0 {
		roles = append(roles, "worker")
	}
	return roles
}

func GetNamespacePods(ctx context.Context, kubeconfig, namespace string, opts ...ClientOption) ([]PodListItem, error) {
	clientset, err := buildClient(kubeconfig, opts...)
	if err != nil {
		return nil, err
	}

	podList, err := clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}

	now := time.Now()
	result := make([]PodListItem, 0, len(podList.Items))
	for _, pod := range podList.Items {
		result = append(result, podListItem(pod, now))
	}
	return result, nil
}

func podListItem(pod corev1.Pod, now time.Time) PodListItem {
	readyContainers := int32(0)
	totalContainers := len(pod.Spec.Containers)
	status := string(pod.Status.Phase)
	restarts := int32(0)
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Ready {
			readyContainers++
		}
		restarts += cs.RestartCount
	}
	if pod.Status.Reason != "" {
		status = pod.Status.Reason
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.State.Waiting != nil && cs.State.Waiting.Reason != "" {
			status = cs.State.Waiting.Reason
		}
	}
	return PodListItem{
		Name:         pod.Name,
		Namespace:    pod.Namespace,
		Status:       status,
		NodeName:     pod.Spec.NodeName,
		PodIP:        pod.Status.PodIP,
		Age:          fmtDuration(now.Sub(pod.CreationTimestamp.Time)),
		Ready:        fmt.Sprintf("%d/%d", readyContainers, totalContainers),
		RestartCount: restarts,
	}
}

func GetNamespaceDeployments(ctx context.Context, kubeconfig, namespace string, opts ...ClientOption) ([]DeploymentListItem, error) {
	clientset, err := buildClient(kubeconfig, opts...)
	if err != nil {
		return nil, err
	}

	deployList, err := clientset.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list deployments: %w", err)
	}
	podList, err := clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}

	now := time.Now()
	result := make([]DeploymentListItem, 0, len(deployList.Items))
	for _, deploy := range deployList.Items {
		selector, err := metav1.LabelSelectorAsSelector(deploy.Spec.Selector)
		if err != nil {
			return nil, fmt.Errorf("build deployment selector %s: %w", deploy.Name, err)
		}

		pods := make([]PodListItem, 0)
		for _, pod := range podList.Items {
			if selector.Matches(labels.Set(pod.Labels)) {
				pods = append(pods, podListItem(pod, now))
			}
		}

		desired := int32(0)
		if deploy.Spec.Replicas != nil {
			desired = *deploy.Spec.Replicas
		}
		result = append(result, DeploymentListItem{
			Name:      deploy.Name,
			Namespace: deploy.Namespace,
			Ready:     fmt.Sprintf("%d/%d", deploy.Status.ReadyReplicas, desired),
			UpToDate:  deploy.Status.UpdatedReplicas,
			Available: deploy.Status.AvailableReplicas,
			Age:       fmtDuration(now.Sub(deploy.CreationTimestamp.Time)),
			Pods:      pods,
		})
	}
	return result, nil
}

func GetNamespaceServices(ctx context.Context, kubeconfig, namespace string, opts ...ClientOption) ([]ServiceListItem, error) {
	clientset, err := buildClient(kubeconfig, opts...)
	if err != nil {
		return nil, err
	}

	svcList, err := clientset.CoreV1().Services(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list services: %w", err)
	}

	now := time.Now()
	result := make([]ServiceListItem, 0, len(svcList.Items))
	for _, svc := range svcList.Items {
		ports := make([]ServicePortItem, 0, len(svc.Spec.Ports))
		for _, p := range svc.Spec.Ports {
			targetPort := p.TargetPort.String()
			if targetPort == "0" {
				targetPort = ""
			}
			ports = append(ports, ServicePortItem{
				Name:       p.Name,
				Port:       p.Port,
				TargetPort: targetPort,
				NodePort:   p.NodePort,
				Protocol:   string(p.Protocol),
			})
		}

		result = append(result, ServiceListItem{
			Name:      svc.Name,
			Namespace: svc.Namespace,
			Type:      string(svc.Spec.Type),
			ClusterIP: svc.Spec.ClusterIP,
			Ports:     ports,
			Age:       fmtDuration(now.Sub(svc.CreationTimestamp.Time)),
		})
	}
	return result, nil
}

func GetNamespaceConfigMaps(ctx context.Context, kubeconfig, namespace string, opts ...ClientOption) ([]ConfigMapListItem, error) {
	clientset, err := buildClient(kubeconfig, opts...)
	if err != nil {
		return nil, err
	}

	cmList, err := clientset.CoreV1().ConfigMaps(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list configmaps: %w", err)
	}

	now := time.Now()
	result := make([]ConfigMapListItem, 0, len(cmList.Items))
	for _, cm := range cmList.Items {
		result = append(result, ConfigMapListItem{
			Name:      cm.Name,
			Namespace: cm.Namespace,
			Data:      cm.Data,
			Age:       fmtDuration(now.Sub(cm.CreationTimestamp.Time)),
		})
	}
	return result, nil
}

func GetNamespaceSecrets(ctx context.Context, kubeconfig, namespace string, opts ...ClientOption) ([]SecretListItem, error) {
	clientset, err := buildClient(kubeconfig, opts...)
	if err != nil {
		return nil, err
	}

	secretList, err := clientset.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list secrets: %w", err)
	}

	now := time.Now()
	result := make([]SecretListItem, 0, len(secretList.Items))
	for _, s := range secretList.Items {
		data := make(map[string]string, len(s.Data))
		for k, v := range s.Data {
			data[k] = base64.StdEncoding.EncodeToString(v)
		}
		result = append(result, SecretListItem{
			Name:      s.Name,
			Namespace: s.Namespace,
			Type:      string(s.Type),
			Data:      data,
			Age:       fmtDuration(now.Sub(s.CreationTimestamp.Time)),
		})
	}
	return result, nil
}

func GetPodDetail(ctx context.Context, kubeconfig, namespace, podName string, opts ...ClientOption) (*PodDetail, error) {
	clientset, err := buildClient(kubeconfig, opts...)
	if err != nil {
		return nil, err
	}

	pod, err := clientset.CoreV1().Pods(namespace).Get(ctx, podName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get pod %s/%s: %w", namespace, podName, err)
	}

	now := time.Now()

	readyContainers := int32(0)
	totalContainers := len(pod.Spec.Containers)
	restarts := int32(0)
	statusByName := make(map[string]*corev1.ContainerStatus, len(pod.Status.ContainerStatuses))
	for i := range pod.Status.ContainerStatuses {
		cs := &pod.Status.ContainerStatuses[i]
		statusByName[cs.Name] = cs
	}
	containers := make([]ContainerDetail, 0, len(pod.Spec.Containers))
	for _, c := range pod.Spec.Containers {
		state := "Unknown"
		ready := false
		cr := int32(0)
		if cs, ok := statusByName[c.Name]; ok {
			ready = cs.Ready
			cr = cs.RestartCount
			restarts += cr
			if ready {
				readyContainers++
			}
			if cs.State.Running != nil {
				state = "Running"
			} else if cs.State.Waiting != nil {
				state = "Waiting: " + cs.State.Waiting.Reason
			} else if cs.State.Terminated != nil {
				state = "Terminated: " + cs.State.Terminated.Reason
			}
		}
		containers = append(containers, ContainerDetail{
			Name:         c.Name,
			Image:        c.Image,
			State:        state,
			Ready:        ready,
			RestartCount: cr,
		})
	}

	status := string(pod.Status.Phase)
	if pod.Status.Reason != "" {
		status = pod.Status.Reason
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.State.Waiting != nil && cs.State.Waiting.Reason != "" {
			status = cs.State.Waiting.Reason
		}
	}

	conditions := make([]ConditionDetail, 0, len(pod.Status.Conditions))
	for _, c := range pod.Status.Conditions {
		conditions = append(conditions, ConditionDetail{
			Type:    string(c.Type),
			Status:  string(c.Status),
			Reason:  c.Reason,
			Message: c.Message,
		})
	}

	events, eventsErr := getPodEvents(ctx, clientset, namespace, podName)
	eventsRestricted := false
	if _, degraded := restrictedNote("events", eventsErr); degraded {
		eventsRestricted = true
		// 403 降级：空切片而非 null——前端事件表格直接读 .length。
		events = []EventDetail{}
	}

	jsonBytes, err := json.Marshal(&pod)
	var yamlData []byte
	if err == nil {
		yamlData, err = yaml.JSONToYAML(jsonBytes)
	}
	if err != nil {
		yamlData = []byte(fmt.Sprintf("error marshaling YAML: %v", err))
	}

	labels := make(map[string]string)
	for k, v := range pod.Labels {
		labels[k] = v
	}
	annotations := make(map[string]string)
	for k, v := range pod.Annotations {
		annotations[k] = v
	}

	return &PodDetail{
		Name:             pod.Name,
		Namespace:        pod.Namespace,
		Status:           status,
		NodeName:         pod.Spec.NodeName,
		PodIP:            pod.Status.PodIP,
		HostIP:           pod.Status.HostIP,
		CreationTime:     pod.CreationTimestamp.Format("2006-01-02 15:04:05"),
		Age:              fmtDuration(now.Sub(pod.CreationTimestamp.Time)),
		Ready:            fmt.Sprintf("%d/%d", readyContainers, totalContainers),
		RestartCount:     restarts,
		QosClass:         string(pod.Status.QOSClass),
		Containers:       containers,
		Conditions:       conditions,
		Events:           events,
		EventsRestricted: eventsRestricted,
		Labels:           labels,
		Annotations:      annotations,
		YAML:             string(yamlData),
	}, nil
}

func getPodEvents(ctx context.Context, clientset *kubernetes.Clientset, namespace, podName string) ([]EventDetail, error) {
	eventsList, err := clientset.CoreV1().Events(namespace).List(ctx, metav1.ListOptions{
		FieldSelector: "involvedObject.name=" + podName,
	})
	if err != nil {
		return nil, err
	}

	result := make([]EventDetail, 0, len(eventsList.Items))
	for _, e := range eventsList.Items {
		result = append(result, EventDetail{
			Type:      e.Type,
			Reason:    e.Reason,
			Message:   e.Message,
			FirstTime: e.FirstTimestamp.Format("2006-01-02 15:04:05"),
			LastTime:  e.LastTimestamp.Format("2006-01-02 15:04:05"),
			Count:     e.Count,
		})
	}
	if result == nil {
		result = []EventDetail{}
	}
	return result, nil
}

func fmtDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		h := int(d.Hours())
		m := int(d.Minutes()) % 60
		return fmt.Sprintf("%dh%dm", h, m)
	}
	days := int(d.Hours()) / 24
	h := int(d.Hours()) % 24
	return fmt.Sprintf("%dd%dh", days, h)
}

func StreamPodLogs(ctx context.Context, kubeconfig, namespace, podName, container string, tailLines int64, opts ...ClientOption) (io.ReadCloser, error) {
	streamOpts := append(append([]ClientOption{}, opts...), WithTimeout(0))
	clientset, err := buildClient(kubeconfig, streamOpts...)
	if err != nil {
		return nil, err
	}

	logOpts := &corev1.PodLogOptions{
		Container: container,
		Follow:    true,
		TailLines: &tailLines,
	}

	req := clientset.CoreV1().Pods(namespace).GetLogs(podName, logOpts)
	stream, err := req.Stream(ctx)
	if err != nil {
		return nil, fmt.Errorf("stream pod logs: %w", err)
	}
	return stream, nil
}

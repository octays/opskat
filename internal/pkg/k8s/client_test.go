package k8s

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// 受限 RBAC（nodes/namespaces 被 403）时集群信息降级返回，但切片字段必须序列化成
// [] 而不是 null——前端直接读 info.nodes.length / info.namespaces.map，null 会让
// 整个集群页抛 "null is not an object" 白屏。
func TestGetClusterInfoRestrictedListsSerializeAsEmptyArrays(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"gitVersion":"v1.31.5+k3s1","platform":"linux/amd64"}`))
		case "/api/v1/nodes":
			_, _ = w.Write([]byte(`{"kind":"NodeList","apiVersion":"v1","metadata":{},"items":[]}`))
		case "/api/v1/namespaces":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"kind":"Status","status":"Failure","reason":"Forbidden","code":403,"message":"namespaces is forbidden"}`))
		case "/apis/authorization.k8s.io/v1/selfsubjectrulesreviews":
			// 固有命名空间探测（default 等）：规则为空，不展示
			_, _ = w.Write([]byte(`{"status":{"resourceRules":[]}}`))
		default:
			t.Logf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	kubeconfig := "apiVersion: v1\nkind: Config\nclusters:\n- name: test\n  cluster:\n    server: " + srv.URL + "\ncontexts:\n- name: test\n  context:\n    cluster: test\n    user: test\ncurrent-context: test\nusers:\n- name: test\n  user: {}\n"

	info, err := GetClusterInfo(context.Background(), kubeconfig)
	require.NoError(t, err)

	// nodes 空列表 / namespaces 被 403：两者都应是空切片而非 nil
	require.NotNil(t, info.Nodes)
	require.NotNil(t, info.Namespaces)
	require.Empty(t, info.Namespaces)
	require.Contains(t, info.Restricted, "namespaces")

	data, err := json.Marshal(info)
	require.NoError(t, err)
	require.Contains(t, string(data), `"nodes":[]`)
	require.Contains(t, string(data), `"namespaces":[]`)
	require.False(t, strings.Contains(string(data), `"namespaces":null`), "namespaces 不能序列化成 null")
}

// Pod 事件被 403 时详情页降级展示，Events 同样必须是空切片而非 null——
// 事件表格直接读 events.length。
func TestGetPodDetailRestrictedEventsSerializeAsEmptyArray(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/namespaces/default/pods/api":
			_, _ = w.Write([]byte(`{"metadata":{"name":"api","namespace":"default","creationTimestamp":"2026-01-01T00:00:00Z"},"spec":{"nodeName":"n1"},"status":{"phase":"Running"}}`))
		case "/api/v1/namespaces/default/events":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"kind":"Status","status":"Failure","reason":"Forbidden","code":403,"message":"events is forbidden"}`))
		default:
			t.Logf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	kubeconfig := "apiVersion: v1\nkind: Config\nclusters:\n- name: test\n  cluster:\n    server: " + srv.URL + "\ncontexts:\n- name: test\n  context:\n    cluster: test\n    user: test\ncurrent-context: test\nusers:\n- name: test\n  user: {}\n"

	detail, err := GetPodDetail(context.Background(), kubeconfig, "default", "api")
	require.NoError(t, err)

	require.NotNil(t, detail.Events)
	require.True(t, detail.EventsRestricted)

	data, err := json.Marshal(detail)
	require.NoError(t, err)
	require.False(t, strings.Contains(string(data), `"events":null`), "events 不能序列化成 null")
}

// 集群级 list namespaces 被 403，但身份在部分命名空间内有权限：以 kubeconfig
// context 命名空间与调用方提示（资产配置的命名空间）为候选，逐个经
// SelfSubjectRulesReview 验证（规则非空即有权限）——有权限的命名空间要出现
// 在列表里，而不是整组消失。SSRR 出错退回 SSAR，再失败不排除候选
// （验证不了 ≠ 没权限）。
func TestGetClusterInfoDiscoversAccessibleNamespacesWhenListForbidden(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"gitVersion":"v1.31.5+k3s1","platform":"linux/amd64"}`))
		case "/api/v1/nodes":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"kind":"Status","status":"Failure","reason":"Forbidden","code":403,"message":"nodes is forbidden"}`))
		case "/api/v1/namespaces":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"kind":"Status","status":"Failure","reason":"Forbidden","code":403,"message":"namespaces is forbidden"}`))
		case "/apis/authorization.k8s.io/v1/selfsubjectrulesreviews":
			var review struct {
				Spec struct {
					Namespace string `json:"namespace"`
				} `json:"spec"`
			}
			_ = json.NewDecoder(r.Body).Decode(&review)
			switch review.Spec.Namespace {
			case "team-allowed":
				// 只有 deployments 规则（没有 pods）——SSAR(list pods) 会误杀，
				// SSRR 必须放行
				_, _ = w.Write([]byte(`{"status":{"resourceRules":[{"verbs":["list"],"resources":["deployments"]}]}}`))
			case "team-denied":
				_, _ = w.Write([]byte(`{"status":{"resourceRules":[]}}`))
			default: // "team-fallback" / "team-unknown"：SSRR 出错
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"kind":"Status","status":"Failure","code":500,"message":"ssrr error"}`))
			}
		case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			var review struct {
				Spec struct {
					ResourceAttributes struct {
						Namespace string `json:"namespace"`
					} `json:"resourceAttributes"`
				} `json:"spec"`
			}
			_ = json.NewDecoder(r.Body).Decode(&review)
			switch review.Spec.ResourceAttributes.Namespace {
			case "team-fallback":
				_, _ = w.Write([]byte(`{"status":{"allowed":true}}`))
			default: // "team-unknown"：SSRR 与 SSAR 都出错，不应据此排除
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"kind":"Status","status":"Failure","code":500,"message":"sse error"}`))
			}
		default:
			t.Logf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	// context 默认命名空间 team-allowed；资产提示其余候选。
	kubeconfig := "apiVersion: v1\nkind: Config\nclusters:\n- name: test\n  cluster:\n    server: " + srv.URL + "\ncontexts:\n- name: test\n  context:\n    cluster: test\n    user: test\n    namespace: team-allowed\ncurrent-context: test\nusers:\n- name: test\n  user: {}\n"

	info, err := GetClusterInfo(context.Background(), kubeconfig,
		WithNamespaceHint("team-denied"), WithNamespaceHint("team-fallback"), WithNamespaceHint("team-unknown"))
	require.NoError(t, err)

	require.Contains(t, info.Restricted, "namespaces")
	require.Contains(t, info.Restricted, "nodes")
	names := make([]string, 0, len(info.Namespaces))
	for _, ns := range info.Namespaces {
		names = append(names, ns.Name)
	}
	require.Contains(t, names, "team-allowed", "仅有 deployments 规则的命名空间（无 pods）必须展示")
	require.Contains(t, names, "team-fallback", "SSRR 失败但 SSAR 放行的候选要展示")
	require.Contains(t, names, "team-unknown", "SSRR/SSAR 都失败的候选不排除")
	require.NotContains(t, names, "team-denied", "SSRR 规则为空的候选不展示")
}

// 候选来源要穷尽所有可机器推导的线索：当前 context 命名空间、SA token 命名空间、
// 其余 context 的命名空间（平台常按命名空间生成多个 context）、调用方提示，
// 以及集群固有命名空间探测（SSRR 验证，有权限才展示）。
func TestNamespaceCandidatesSources(t *testing.T) {
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"kubernetes.io":{"serviceaccount":{"namespace":"sa-ns"}}}`))
	token := "header." + claims + ".signature"
	kubeconfig := "apiVersion: v1\nkind: Config\nclusters:\n- name: test\n  cluster:\n    server: http://x\ncontexts:\n- name: cur\n  context:\n    cluster: test\n    user: sa\n    namespace: team-cur\n- name: other\n  context:\n    cluster: test\n    user: plain\n    namespace: team-other\n- name: third\n  context:\n    cluster: test\n    user: plain\ncurrent-context: cur\nusers:\n- name: sa\n  user:\n    token: " + token + "\n- name: plain\n  user: {}\n"

	require.Equal(t,
		[]string{"team-cur", "sa-ns", "team-other", "team-hint", "default", "kube-system", "kube-public", "kube-node-lease"},
		namespaceCandidates(kubeconfig, WithNamespaceHint("team-hint")),
	)
}

// SA token（JWT）里的命名空间是受限身份最可靠的线索：能解出来就要作为候选。
func TestJwtServiceAccountNamespace(t *testing.T) {
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"kubernetes.io":{"serviceaccount":{"namespace":"sa-ns"}}}`))
	require.Equal(t, "sa-ns", jwtServiceAccountNamespace("header."+claims+".signature"))
	require.Equal(t, "", jwtServiceAccountNamespace("not-a-jwt"))
	require.Equal(t, "", jwtServiceAccountNamespace(""))
}

// Rancher 生成的 kubeconfig（server 为 https://host/k8s/clusters/<id>）：list
// namespaces 被拒时经同一凭据访问 steve API（/v3/clusters/<id>/namespaces），
// 该列表按 Rancher 权限过滤——受限身份的命名空间要能全部枚举出来。
func TestGetClusterInfoDiscoversNamespacesViaRancher(t *testing.T) {
	// clientcmd 只在 TLS 传输下合并 token（IsConfigTransportTLS），fake server
	// 须是 https + insecure-skip-tls-verify，认证头才会发出。
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer rancher-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"kind":"Status","code":401}`))
			return
		}
		switch r.URL.Path {
		case "/k8s/clusters/c-test/version":
			_, _ = w.Write([]byte(`{"gitVersion":"v1.31.5+k3s1","platform":"linux/amd64"}`))
		case "/k8s/clusters/c-test/api/v1/nodes":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"kind":"Status","status":"Failure","reason":"Forbidden","code":403,"message":"nodes is forbidden"}`))
		case "/k8s/clusters/c-test/api/v1/namespaces":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"kind":"Status","status":"Failure","reason":"Forbidden","code":403,"message":"namespaces is forbidden"}`))
		case "/v3/clusters/c-test/namespaces":
			_, _ = w.Write([]byte(`{"type":"collection","data":[
				{"id":"middleware","name":"middleware","state":"active"},
				{"id":"monitoring","name":"monitoring","state":"active"},
				{"id":"novo-one","name":"novo-one","state":"active"}
			]}`))
		default:
			t.Logf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	// Rancher 形态：server 走 /k8s/clusters/<id> 代理，token 非 JWT，context 无
	// namespace——三个常规线索全部为空，只能靠 steve API 发现。
	kubeconfig := "apiVersion: v1\nkind: Config\nclusters:\n- name: dev\n  cluster:\n    server: " + srv.URL + "/k8s/clusters/c-test\n    insecure-skip-tls-verify: true\ncontexts:\n- name: dev\n  context:\n    cluster: dev\n    user: rancher\ncurrent-context: dev\nusers:\n- name: rancher\n  user:\n    token: rancher-token\n"

	info, err := GetClusterInfo(context.Background(), kubeconfig)
	require.NoError(t, err)

	require.Contains(t, info.Restricted, "namespaces")
	require.Equal(t,
		[]NamespaceInfo{
			{Name: "middleware", Status: "Active"},
			{Name: "monitoring", Status: "Active"},
			{Name: "novo-one", Status: "Active"},
		},
		info.Namespaces,
	)
}

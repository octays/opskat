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

// SA token（JWT）里的命名空间是受限身份最可靠的线索：能解出来就要作为候选。
func TestServiceAccountNamespaceFromKubeconfigToken(t *testing.T) {
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"kubernetes.io":{"serviceaccount":{"namespace":"sa-ns"}}}`))
	token := "header." + claims + ".signature"
	kubeconfig := "apiVersion: v1\nkind: Config\nclusters:\n- name: test\n  cluster:\n    server: http://x\ncontexts:\n- name: test\n  context:\n    cluster: test\n    user: test\ncurrent-context: test\nusers:\n- name: test\n  user:\n    token: " + token + "\n"
	require.Equal(t, "sa-ns", serviceAccountNamespace(kubeconfig, ""))

	require.Equal(t, "", serviceAccountNamespace("apiVersion: v1\nkind: Config\nclusters:\n- name: test\n  cluster:\n    server: http://x\ncontexts:\n- name: test\n  context:\n    cluster: test\n    user: test\ncurrent-context: test\nusers:\n- name: test\n  user: {}\n", ""), "无 token 解不出命名空间")
}

package k8s

import (
	"context"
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

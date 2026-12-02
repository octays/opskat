package k8s

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// rollout restart 的实现是给 spec.template 打 kubectl.kubernetes.io/restartedAt
// 注解（kubectl rollout restart 同款）：注解变化触发 ReplicaSet 滚动。测试守护
// patch 的类型（StrategicMergePatch）与载荷里注解键的存在。
func TestRestartWorkloadPatchesTemplateAnnotation(t *testing.T) {
	var gotPath, gotPatchType string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotPatchType = r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	kubeconfig := "apiVersion: v1\nkind: Config\nclusters:\n- name: test\n  cluster:\n    server: " + srv.URL + "\ncontexts:\n- name: test\n  context:\n    cluster: test\n    user: test\ncurrent-context: test\nusers:\n- name: test\n  user: {}\n"

	require.NoError(t, RestartWorkload(context.Background(), kubeconfig, "default", KindDaemonSet, "my-ds"))
	require.True(t, strings.HasPrefix(gotPath, "/apis/apps/v1/namespaces/default/daemonsets/my-ds"), gotPath)
	require.Contains(t, gotPatchType, "strategic-merge-patch")
	annotations := gotBody["spec"].(map[string]any)["template"].(map[string]any)["metadata"].(map[string]any)["annotations"].(map[string]any)
	require.Contains(t, annotations, "kubectl.kubernetes.io/restartedAt")

	require.NoError(t, RestartWorkload(context.Background(), kubeconfig, "default", KindStatefulSet, "my-sts"))
	require.True(t, strings.HasPrefix(gotPath, "/apis/apps/v1/namespaces/default/statefulsets/my-sts"), gotPath)

	require.Error(t, RestartWorkload(context.Background(), kubeconfig, "default", KindCronJob, "x"), "cronjob 不支持 rollout restart")
}

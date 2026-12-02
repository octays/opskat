package update_svc

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// 共享出口（公司 NAT / 公共代理）上匿名 API 配额（60 次/小时，按 IP）常被邻居
// 耗尽，检查更新 403。配置了 GitHub Token 的请求带 Authorization 头，配额升到
// 按用户 5000 次/小时；未配置时不带（匿名行为不变）。
func TestFetchReleaseAttachesGitHubTokenWhenConfigured(t *testing.T) {
	var auth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		_, _ = fmt.Fprint(w, `{"tag_name":"v1.2.3"}`)
	}))
	t.Cleanup(srv.Close)

	prevBase, prevProvider := apiBaseURL, githubTokenProvider
	apiBaseURL = srv.URL + "/repos/" + githubRepo
	defer func() {
		apiBaseURL = prevBase
		githubTokenProvider = prevProvider
	}()

	githubTokenProvider = nil
	_, err := fetchRelease(ChannelStable)
	require.NoError(t, err)
	require.Empty(t, auth.Load(), "anonymous request must not carry Authorization")

	githubTokenProvider = func() string { return "ghp_testtoken" }
	_, err = fetchRelease(ChannelStable)
	require.NoError(t, err)
	require.Equal(t, "Bearer ghp_testtoken", auth.Load())
}

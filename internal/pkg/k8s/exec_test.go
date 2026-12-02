package k8s

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// exec 的 URL 参数必须与实际提供的流一致（kubectl 同款约定）：服务端会等
// 每个通告的流被客户端创建后才启动命令，多通告一个没人创建的流，命令永远
// 不执行——容器文件下载（stdin=nil）/上传（stdout=nil）正是这样卡死的。
func TestExecAdvertisesOnlyProvidedStreams(t *testing.T) {
	stdin := strings.NewReader("x")
	var buf bytes.Buffer

	cases := []struct {
		name                  string
		stdin                 io.Reader
		stdout, stderr        io.Writer
		tty                   bool
		wantStdin, wantStdout bool
		wantStderr            bool
	}{
		// 下载：tar cf - 的输出搬到本地，无 stdin；stderr 捕获错误信息
		{"download", nil, &buf, &buf, false, false, true, true},
		// 上传：本地文件经 stdin 灌进 tar xf -，无 stdout
		{"upload", stdin, nil, &buf, false, true, false, true},
		// 终端：tty 下 stderr 并入 stdout，不单列
		{"terminal", stdin, &buf, nil, true, true, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gotStdin, gotStdout, gotStderr := advertisedStreams(c.stdin, c.stdout, c.stderr, c.tty)
			require.Equal(t, c.wantStdin, gotStdin, "stdin 参数应与是否提供 stdin 流一致")
			require.Equal(t, c.wantStdout, gotStdout, "stdout 参数应与是否提供 stdout 流一致")
			require.Equal(t, c.wantStderr, gotStderr, "stderr 参数应与是否提供 stderr 流一致")
		})
	}
}

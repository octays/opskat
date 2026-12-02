package k8s

import (
	"context"
	"fmt"
	"io"
	"net/http"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/streaming/pkg/httpstream"
)

// sizeQueue 把终端尺寸更新喂给 remotecommand（TerminalSizeQueue 的通道实现）。
// 非阻塞投递：旧尺寸未被消费时丢弃，始终以最新一次 resize 为准。
type sizeQueue struct {
	ch chan remotecommand.TerminalSize
}

func newSizeQueue() *sizeQueue { return &sizeQueue{ch: make(chan remotecommand.TerminalSize, 4)} }

func (q *sizeQueue) Next() *remotecommand.TerminalSize {
	size, ok := <-q.ch
	if !ok {
		return nil
	}
	return &size
}

func (q *sizeQueue) resize(cols, rows uint16) {
	select {
	case q.ch <- remotecommand.TerminalSize{Width: cols, Height: rows}:
	default:
	}
}

func (q *sizeQueue) close() { close(q.ch) }

// TerminalSession 是容器内交互式终端的句柄：Write 写 stdin，Resize 更新尺寸，
// Close 结束会话。输出经 StartTerminal 的 onOutput 持续回调。
type TerminalSession struct {
	sizes  *sizeQueue
	cancel context.CancelFunc
	stdin  *io.PipeWriter
	done   chan struct{}
	err    error
}

// Write 向终端写入（键盘输入）。
func (s *TerminalSession) Write(p []byte) (int, error) { return s.stdin.Write(p) }

// Resize 更新终端尺寸。
func (s *TerminalSession) Resize(cols, rows uint16) { s.sizes.resize(cols, rows) }

// Close 结束终端会话并等待流收尾。可重复调用。
func (s *TerminalSession) Close() error {
	s.cancel()
	<-s.done
	return nil
}

// Err 返回会话结束原因（Close 后有效）；正常退出为 nil。
func (s *TerminalSession) Err() error { return s.err }

// ExecStream 在容器内执行一次命令并流式搬运标准流（kubectl exec 底层）。
// 命令随 ctx 取消而中断。
func ExecStream(ctx context.Context, kubeconfig, namespace, pod, container string, cmd []string,
	stdin io.Reader, stdout, stderr io.Writer, opts ...ClientOption) error {
	executor, err := buildExecutor(kubeconfig, namespace, pod, container, cmd, false, opts...)
	if err != nil {
		return err
	}
	return executor.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin: stdin, Stdout: stdout, Stderr: stderr,
	})
}

// StartTerminal 打开容器内交互式终端（/bin/sh，TTY），返回可写会话。输出经
// onOutput 回调原始字节；会话结束（退出/断连）时 onClosed 携带原因。
// 不做 kubectl 的 bash→sh 兜底链：逐个尝试要多一次往返且首个失败错误不直观；
// /bin/sh 几乎所有镜像都有（alpine 亦然），需要 bash 的用户在会话里自行再起。
func StartTerminal(kubeconfig, namespace, pod, container string, cols, rows uint16,
	onOutput func([]byte), onClosed func(err error), opts ...ClientOption) (*TerminalSession, error) {
	executor, err := buildExecutor(kubeconfig, namespace, pod, container, []string{"/bin/sh"}, true, opts...)
	if err != nil {
		return nil, err
	}
	stdinReader, stdinWriter := io.Pipe()
	sizes := newSizeQueue()
	sizes.resize(cols, rows)
	ctx, cancel := context.WithCancel(context.Background())
	sess := &TerminalSession{sizes: sizes, cancel: cancel, stdin: stdinWriter, done: make(chan struct{})}
	go func() {
		defer close(sess.done)
		defer sizes.close()
		defer func() { _ = stdinWriter.Close() }()
		sess.err = executor.StreamWithContext(ctx, remotecommand.StreamOptions{
			Stdin:             stdinReader,
			Stdout:            writerFunc(onOutput),
			Tty:               true, // TTY 下 stderr 并入 stdout
			TerminalSizeQueue: sizes,
		})
		onClosed(sess.err)
	}()
	return sess, nil
}

// buildExecutor 构造 exec 执行器：SPDY 优先、WebSocket 回退（kubectl 同款策略）。
// 代理链/隧道经 ClientOption 的 Dial 注入，与其它 k8s 调用走同一条网络路径。
func buildExecutor(kubeconfig, namespace, pod, container string, cmd []string, tty bool, opts ...ClientOption) (remotecommand.Executor, error) {
	config, err := buildRestConfig(kubeconfig, opts...)
	if err != nil {
		return nil, err
	}
	// exec 是长会话，不吃查询用的默认 30s 超时。
	config.Timeout = 0
	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("create k8s clientset: %w", err)
	}
	reqURL := clientset.CoreV1().RESTClient().
		Post().
		Resource("pods").
		Namespace(namespace).
		Name(pod).
		SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Command:   cmd,
			Container: container,
			Stdin:     true,
			Stdout:    true,
			Stderr:    !tty,
			TTY:       tty,
		}, scheme.ParameterCodec).
		URL()
	spdy, err := remotecommand.NewSPDYExecutor(config, http.MethodPost, reqURL)
	if err != nil {
		return nil, fmt.Errorf("build SPDY executor: %w", err)
	}
	ws, err := remotecommand.NewWebSocketExecutor(config, http.MethodPost, reqURL.String())
	if err != nil {
		return nil, fmt.Errorf("build websocket executor: %w", err)
	}
	executor, err := remotecommand.NewFallbackExecutor(spdy, ws, httpstream.IsUpgradeFailure)
	if err != nil {
		return nil, fmt.Errorf("build fallback executor: %w", err)
	}
	return executor, nil
}

type writerFunc func([]byte)

func (f writerFunc) Write(p []byte) (int, error) {
	f(p)
	return len(p), nil
}

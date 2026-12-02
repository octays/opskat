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
	executor, err := buildExecutor(kubeconfig, namespace, pod, container, cmd, stdin, stdout, stderr, false, opts...)
	if err != nil {
		return err
	}
	return executor.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin: stdin, Stdout: stdout, Stderr: stderr,
	})
}

// StartTerminal 打开容器内交互式终端（Rancher 同款引导：bash 优先、退回 sh，
// TERM=xterm-256color），返回可写会话。输出经 onOutput 回调原始字节；会话结束
// （退出/断连）时 onClosed 携带原因。
func StartTerminal(kubeconfig, namespace, pod, container string, cols, rows uint16,
	onOutput func([]byte), onClosed func(err error), opts ...ClientOption) (*TerminalSession, error) {
	// Rancher 同款引导：优先 bash（有 script 时经 script -q -c 包一层保证 pty 语义），
	// 退回 /bin/sh；TERM=xterm-256color 让 vim/htop 等全彩程序正常渲染。
	stdinReader, stdinWriter := io.Pipe()
	executor, err := buildExecutor(kubeconfig, namespace, pod, container, []string{"/bin/sh", "-c",
		`TERM=xterm-256color; export TERM; [ -x /bin/bash ] && ([ -x /usr/bin/script ] && /usr/bin/script -q -c "/bin/bash" /dev/null || exec /bin/bash) || exec /bin/sh`,
	}, stdinReader, writerFunc(onOutput), nil, true, opts...)
	if err != nil {
		_ = stdinWriter.Close()
		return nil, err
	}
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

// advertisedStreams 计算 exec 请求应通告的标准流（kubectl 同款约定）：URL 参数
// 必须与 StreamOptions 实际提供的流一致——服务端会等每个通告的流被客户端创建
// 后才启动命令，多通告一个没人创建的流，命令永远不执行。tty 下 stderr 并入
// stdout，不单列。
func advertisedStreams(stdin io.Reader, stdout, stderr io.Writer, tty bool) (in, out, errOut bool) {
	return stdin != nil, stdout != nil, stderr != nil && !tty
}

// buildExecutor 构造 exec 执行器：SPDY 优先、WebSocket 回退（kubectl 同款策略）。
// 代理链/隧道经 ClientOption 的 Dial 注入，与其它 k8s 调用走同一条网络路径。
func buildExecutor(kubeconfig, namespace, pod, container string, cmd []string,
	stdin io.Reader, stdout, stderr io.Writer, tty bool, opts ...ClientOption) (remotecommand.Executor, error) {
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
	stdinOn, stdoutOn, stderrOn := advertisedStreams(stdin, stdout, stderr, tty)
	reqURL := clientset.CoreV1().RESTClient().
		Post().
		Resource("pods").
		Namespace(namespace).
		Name(pod).
		SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Command:   cmd,
			Container: container,
			Stdin:     stdinOn,
			Stdout:    stdoutOn,
			Stderr:    stderrOn,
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

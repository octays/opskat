package k8s

// Pod 容器终端（kubectl exec -it）与容器文件上传/下载（kubectl cp 同款：exec + tar 流）。

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/wailsapp/wails/v3/pkg/application"
	"go.uber.org/zap"

	"github.com/octays/opskat/internal/desktop"
	k8spkg "github.com/octays/opskat/internal/pkg/k8s"
	"github.com/octays/opskat/internal/pkg/notifycenter"
	"github.com/octays/opskat/internal/pkg/streambatch"
	"github.com/octays/opskat/internal/pkg/transfer"
)

// --- Pod 容器终端 ---

// StartK8sPodTerminal 在 Pod 容器内打开交互式 /bin/sh 终端，返回 sessionID。
// 输出经 "k8s:terminal:<sessionID>" 事件发送（base64 字符串载荷，与 ssh:data 同形），
// 攒批以避免高频 EventsEmit 堵住前端事件队列；会话结束经
// "k8s:terminal-closed:<sessionID>"（载荷为结束原因，正常退出为空串）。
func (k *K8s) StartK8sPodTerminal(assetID int64, namespace, pod, container string, cols, rows int) (string, error) {
	if assetID <= 0 || namespace == "" || pod == "" || container == "" {
		return "", fmt.Errorf("invalid request: assetID, namespace, pod and container are required")
	}
	c, err := k.loadK8sCall(k.ctx, assetID)
	if err != nil {
		return "", err
	}
	sessionID := transfer.GenerateID("k8sterm")
	batch := streambatch.New(streambatch.DefaultWindow, streambatch.DefaultMaxBytes, func(data []byte) {
		application.Get().Event.Emit("k8s:terminal:"+sessionID, base64.StdEncoding.EncodeToString(data))
	})
	sess, err := k8spkg.StartTerminal(c.kubeconfig, namespace, pod, container, uint16(cols), uint16(rows),
		batch.Add,
		func(closeErr error) {
			batch.Close() // 尾批先于 closed 事件送达
			k.podTerms.Delete(sessionID)
			reason := ""
			if closeErr != nil && !errors.Is(closeErr, context.Canceled) {
				reason = closeErr.Error()
			}
			application.Get().Event.Emit("k8s:terminal-closed:"+sessionID, reason)
		},
		c.opts...)
	if err != nil {
		return "", fmt.Errorf("打开容器终端失败: %w", err)
	}
	k.podTerms.Store(sessionID, sess)
	return sessionID, nil
}

// WriteK8sPodTerminal 向容器终端写入键盘输入（base64）。
func (k *K8s) WriteK8sPodTerminal(sessionID, dataB64 string) error {
	sess, ok := k.podTerms.Load(sessionID)
	if !ok {
		return fmt.Errorf("终端会话不存在: %s", sessionID)
	}
	data, err := base64.StdEncoding.DecodeString(dataB64)
	if err != nil {
		return fmt.Errorf("解码输入失败: %w", err)
	}
	_, err = sess.(*k8spkg.TerminalSession).Write(data)
	return err
}

// ResizeK8sPodTerminal 调整容器终端尺寸。
func (k *K8s) ResizeK8sPodTerminal(sessionID string, cols, rows int) error {
	sess, ok := k.podTerms.Load(sessionID)
	if !ok {
		return fmt.Errorf("终端会话不存在: %s", sessionID)
	}
	sess.(*k8spkg.TerminalSession).Resize(uint16(cols), uint16(rows))
	return nil
}

// StopK8sPodTerminal 结束容器终端会话。
func (k *K8s) StopK8sPodTerminal(sessionID string) {
	if sess, ok := k.podTerms.LoadAndDelete(sessionID); ok {
		if err := sess.(*k8spkg.TerminalSession).Close(); err != nil {
			logger.Ctx(k.ctx).Warn("close pod terminal", zap.String("sessionID", sessionID), zap.Error(err))
		}
	}
}

// --- 容器文件上传 / 下载（exec + tar，kubectl cp 同款机制）---

// K8sPodFileDownload 下载容器内文件/目录到本地（目录经 tar 递归打包），
// 返回 transferID；用户取消保存对话框时返回空串。
func (k *K8s) K8sPodFileDownload(assetID int64, namespace, pod, container, remotePath string) (string, error) {
	if assetID <= 0 || namespace == "" || pod == "" || container == "" || remotePath == "" {
		return "", fmt.Errorf("invalid request: assetID, namespace, pod, container and remotePath are required")
	}
	localPath, err := desktop.SaveFile(application.SaveFileDialogOptions{
		Filename: path.Base(remotePath),
		Title:    "保存到本地",
	})
	if err != nil {
		return "", fmt.Errorf("保存文件对话框失败: %w", err)
	}
	if localPath == "" {
		return "", nil // 用户取消
	}
	c, err := k.loadK8sCall(k.ctx, assetID)
	if err != nil {
		return "", err
	}
	transferID := transfer.GenerateID("k8s")
	go k.podDownload(transferID, c, namespace, pod, container, remotePath, localPath)
	return transferID, nil
}

func (k *K8s) podDownload(transferID string, c *k8sCallContext, namespace, pod, container, remotePath, localPath string) {
	ctx, cancel := context.WithCancel(k.ctx)
	k.k8sTransfers.Store(transferID, cancel)
	defer func() {
		k.k8sTransfers.Delete(transferID)
		cancel()
	}()

	emitProgress := func(p transfer.Progress) {
		application.Get().Event.Emit("transfer:progress:"+transferID, p)
	}
	emitFinal := func(err error) {
		emitTransferFinal(transferID, err, filepath.Base(localPath))
	}

	localFile, err := os.Create(localPath) //nolint:gosec // 路径来自原生保存对话框
	if err != nil {
		emitFinal(fmt.Errorf("创建本地文件失败: %w", err))
		return
	}
	defer func() { _ = localFile.Close() }()

	// tar 流式输出，总量未知（BytesTotal=0，前端按不确定进度渲染）。
	tracked := transfer.NewTracker(transferID, 1, 0, emitProgress).File(path.Base(remotePath), 0)
	var errBuf bytes.Buffer
	err = k8spkg.ExecStream(ctx, c.kubeconfig, namespace, pod, container,
		[]string{"tar", "cf", "-", "-C", path.Dir(remotePath), path.Base(remotePath)},
		nil, tracked.Writer(ctx, localFile), &errBuf, c.opts...)
	if err != nil {
		_ = os.Remove(localPath)
		emitFinal(fmt.Errorf("下载失败: %w", execErrDetail(err, errBuf.String())))
		return
	}
	tracked.Done()
	emitFinal(nil)
}

// K8sPodFileUpload 弹出本地多选对话框，把所选文件逐一上传到容器内目录
// （每文件一个 tar 流），返回 transferID；取消选择返回空串。
func (k *K8s) K8sPodFileUpload(assetID int64, namespace, pod, container, remoteDir string) (string, error) {
	if assetID <= 0 || namespace == "" || pod == "" || container == "" || remoteDir == "" {
		return "", fmt.Errorf("invalid request: assetID, namespace, pod, container and remoteDir are required")
	}
	localPaths, err := desktop.OpenFiles(application.OpenFileDialogOptions{
		Title: "选择上传文件",
	})
	if err != nil {
		return "", fmt.Errorf("打开文件对话框失败: %w", err)
	}
	if len(localPaths) == 0 {
		return "", nil // 用户取消
	}
	c, err := k.loadK8sCall(k.ctx, assetID)
	if err != nil {
		return "", err
	}
	transferID := transfer.GenerateID("k8s")
	go k.podUpload(transferID, c, namespace, pod, container, remoteDir, localPaths)
	return transferID, nil
}

func (k *K8s) podUpload(transferID string, c *k8sCallContext, namespace, pod, container, remoteDir string, localPaths []string) {
	ctx, cancel := context.WithCancel(k.ctx)
	k.k8sTransfers.Store(transferID, cancel)
	defer func() {
		k.k8sTransfers.Delete(transferID)
		cancel()
	}()

	emitProgress := func(p transfer.Progress) {
		application.Get().Event.Emit("transfer:progress:"+transferID, p)
	}
	var bytesTotal int64
	for _, p := range localPaths {
		if info, err := os.Stat(p); err == nil {
			bytesTotal += info.Size()
		}
	}
	tracker := transfer.NewTracker(transferID, len(localPaths), bytesTotal, emitProgress)

	for _, localPath := range localPaths {
		info, err := os.Stat(localPath)
		if err != nil {
			emitTransferFinal(transferID, fmt.Errorf("stat %s: %w", localPath, err), filepath.Base(localPath))
			return
		}
		file, err := os.Open(localPath) //nolint:gosec // 路径来自原生文件对话框
		if err != nil {
			emitTransferFinal(transferID, fmt.Errorf("打开本地文件失败: %w", err), filepath.Base(localPath))
			return
		}
		// 容器内解包：tar xf - -C <remoteDir>。
		trackedFile := tracker.File(filepath.Base(localPath), info.Size())
		var errBuf bytes.Buffer
		err = k8spkg.ExecStream(ctx, c.kubeconfig, namespace, pod, container,
			[]string{"tar", "xf", "-", "-C", remoteDir},
			trackedFile.Reader(ctx, file), nil, &errBuf, c.opts...)
		_ = file.Close()
		if err != nil {
			emitTransferFinal(transferID, fmt.Errorf("上传失败: %w", execErrDetail(err, errBuf.String())), filepath.Base(localPath))
			return
		}
		trackedFile.Done()
	}
	emitTransferFinal(transferID, nil, fmt.Sprintf("%d 个文件", len(localPaths)))
}

// execErrDetail 把容器内命令的 stderr（如 tar 的 "No such file or directory"）
// 拼进错误信息；空 stderr 不加尾巴。
func execErrDetail(err error, stderr string) error {
	if detail := strings.TrimSpace(stderr); detail != "" {
		return fmt.Errorf("%w (%s)", err, detail)
	}
	return err
}

// K8sCancelTransfer 取消一路容器文件传输。
func (k *K8s) K8sCancelTransfer(transferID string) {
	if cancel, ok := k.k8sTransfers.LoadAndDelete(transferID); ok {
		cancel.(context.CancelFunc)()
	}
}

// emitTransferFinal 发出终态事件（仅 error 带文案）并送后台系统通知（取消不打扰）。
func emitTransferFinal(transferID string, err error, subject string) {
	ev := transfer.Progress{TransferID: transferID, Status: transfer.StatusDone}
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled):
		ev.Status = transfer.StatusCancelled
	default:
		ev.Status = transfer.StatusError
		ev.Error = err.Error()
	}
	application.Get().Event.Emit("transfer:progress:"+transferID, ev)
	notifycenter.TransferFinished(context.Background(), ev.Status, subject)
}

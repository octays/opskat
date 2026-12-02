package k8s

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/octays/opskat/internal/assettype"
	"github.com/octays/opskat/internal/model/entity/asset_entity"
	k8spkg "github.com/octays/opskat/internal/pkg/k8s"
	"github.com/octays/opskat/internal/pkg/proxychain"
	"github.com/octays/opskat/internal/pkg/socksdial"
	"github.com/octays/opskat/internal/pkg/streambatch"
	"github.com/octays/opskat/internal/service/asset_svc"
	"github.com/octays/opskat/internal/service/credential_resolver"
	"github.com/octays/opskat/internal/sshpool"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/wailsapp/wails/v3/pkg/application"
	"go.uber.org/zap"
)

// k8sCallContext 加载 K8S 资产时返回的所有调用上下文。
// kubeconfig 是已解密的 YAML 文本，opts 已带上 SSH 隧道 dial 函数（若配置）。
type k8sCallContext struct {
	kubeconfig string
	opts       []k8spkg.ClientOption
	// namespace 是资产配置的默认命名空间：集群级 list namespaces 被 RBAC 拒绝
	// 时作为候选线索传给 GetClusterInfo。
	namespace string
}

// loadK8sCall 校验资产、解析 K8S 配置、解密 kubeconfig、构造 ClientOption。
func (k *K8s) loadK8sCall(ctx context.Context, assetID int64) (*k8sCallContext, error) {
	asset, err := asset_svc.Asset().Get(ctx, assetID)
	if err != nil {
		return nil, fmt.Errorf("get asset: %w", err)
	}
	if !asset.IsK8s() {
		return nil, fmt.Errorf("asset %d is not a K8S cluster", assetID)
	}
	cfg, err := asset.GetK8sConfig()
	if err != nil {
		return nil, fmt.Errorf("get K8S config: %w", err)
	}
	if cfg.Kubeconfig == "" {
		return nil, fmt.Errorf("no kubeconfig configured for this K8S asset")
	}
	h, ok := assettype.Get(asset_entity.AssetTypeK8s)
	if !ok {
		return nil, fmt.Errorf("k8s asset type handler not registered")
	}
	kubeconfig, err := h.ResolvePassword(ctx, asset)
	if err != nil {
		return nil, fmt.Errorf("decrypt kubeconfig: %w", err)
	}
	opts, err := k.k8sClientOptions(ctx, asset, cfg)
	if err != nil {
		return nil, fmt.Errorf("resolve K8S proxy chain: %w", err)
	}
	return &k8sCallContext{
		kubeconfig: kubeconfig,
		opts:       opts,
		namespace:  cfg.Namespace,
	}, nil
}

// runK8sCall 是 9 个 GetK8sNamespace*/GetK8sClusterInfo/GetK8sPodDetail 共用的模板：
// 加载上下文 → 调用 fn → JSON 序列化。
func (k *K8s) runK8sCall(assetID int64, label string, fn func(ctx context.Context, c *k8sCallContext) (any, error)) (string, error) {
	ctx, cancel := context.WithTimeout(k.ctx, 30*time.Second)
	defer cancel()

	c, err := k.loadK8sCall(ctx, assetID)
	if err != nil {
		return "", err
	}
	result, err := fn(ctx, c)
	if err != nil {
		return "", fmt.Errorf("%s: %w", label, err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		return "", fmt.Errorf("marshal %s: %w", label, err)
	}
	return string(data), nil
}

func (k *K8s) GetK8sClusterInfo(assetID int64) (string, error) {
	return k.runK8sCall(assetID, "get K8S cluster info", func(ctx context.Context, c *k8sCallContext) (any, error) {
		// 资产配置的命名空间作为降级发现的候选之一（受限 RBAC 场景）。
		return k8spkg.GetClusterInfo(ctx, c.kubeconfig, append(c.opts, k8spkg.WithNamespaceHint(c.namespace))...)
	})
}

func (k *K8s) GetK8sNamespaceResources(assetID int64, namespace string) (string, error) {
	return k.runK8sCall(assetID, "get K8S namespace resources", func(ctx context.Context, c *k8sCallContext) (any, error) {
		return k8spkg.GetNamespaceResources(ctx, c.kubeconfig, namespace, c.opts...)
	})
}

func (k *K8s) GetK8sNamespacePods(assetID int64, namespace string) (string, error) {
	return k.runK8sCall(assetID, "get K8S namespace pods", func(ctx context.Context, c *k8sCallContext) (any, error) {
		return k8spkg.GetNamespacePods(ctx, c.kubeconfig, namespace, c.opts...)
	})
}

// GetK8sNamespaceWorkloads 列出命名空间内指定类别的工作负载（Job/CronJob/
// DaemonSet/StatefulSet），kind 见 k8spkg.Kind*。
func (k *K8s) GetK8sNamespaceWorkloads(assetID int64, namespace, kind string) (string, error) {
	if kind == "" {
		return "", fmt.Errorf("invalid request: kind is required")
	}
	return k.runK8sCall(assetID, "get K8S namespace workloads", func(ctx context.Context, c *k8sCallContext) (any, error) {
		return k8spkg.GetNamespaceWorkloads(ctx, c.kubeconfig, namespace, kind, c.opts...)
	})
}

// RestartK8sWorkload 对 Deployment/DaemonSet/StatefulSet 执行 rollout restart。
func (k *K8s) RestartK8sWorkload(assetID int64, namespace, kind, name string) error {
	ctx, cancel := context.WithTimeout(k.ctx, 30*time.Second)
	defer cancel()
	c, err := k.loadK8sCall(ctx, assetID)
	if err != nil {
		return err
	}
	return k8spkg.RestartWorkload(ctx, c.kubeconfig, namespace, kind, name, c.opts...)
}

func (k *K8s) GetK8sNamespaceDeployments(assetID int64, namespace string) (string, error) {
	return k.runK8sCall(assetID, "get K8S namespace deployments", func(ctx context.Context, c *k8sCallContext) (any, error) {
		return k8spkg.GetNamespaceDeployments(ctx, c.kubeconfig, namespace, c.opts...)
	})
}

func (k *K8s) GetK8sNamespaceServices(assetID int64, namespace string) (string, error) {
	return k.runK8sCall(assetID, "get K8S namespace services", func(ctx context.Context, c *k8sCallContext) (any, error) {
		return k8spkg.GetNamespaceServices(ctx, c.kubeconfig, namespace, c.opts...)
	})
}

func (k *K8s) GetK8sNamespaceConfigMaps(assetID int64, namespace string) (string, error) {
	return k.runK8sCall(assetID, "get K8S namespace configmaps", func(ctx context.Context, c *k8sCallContext) (any, error) {
		return k8spkg.GetNamespaceConfigMaps(ctx, c.kubeconfig, namespace, c.opts...)
	})
}

func (k *K8s) GetK8sNamespaceSecrets(assetID int64, namespace string) (string, error) {
	return k.runK8sCall(assetID, "get K8S namespace secrets", func(ctx context.Context, c *k8sCallContext) (any, error) {
		return k8spkg.GetNamespaceSecrets(ctx, c.kubeconfig, namespace, c.opts...)
	})
}

func (k *K8s) GetK8sPodDetail(assetID int64, namespace, podName string) (string, error) {
	return k.runK8sCall(assetID, "get K8S pod detail", func(ctx context.Context, c *k8sCallContext) (any, error) {
		return k8spkg.GetPodDetail(ctx, c.kubeconfig, namespace, podName, c.opts...)
	})
}

func (k *K8s) StartK8sPodLogs(assetID int64, namespace, podName, container string, tailLines int64) (string, error) {
	loadCtx, loadCancel := context.WithTimeout(k.ctx, 30*time.Second)
	defer loadCancel()
	c, err := k.loadK8sCall(loadCtx, assetID)
	if err != nil {
		return "", err
	}

	streamID := fmt.Sprintf("k8s-log-%d", k.logStreamCounter.Add(1))
	ctx, cancel := context.WithCancel(k.ctx)
	k.logStreams.Store(streamID, cancel)

	reader, err := k8spkg.StreamPodLogs(ctx, c.kubeconfig, namespace, podName, container, tailLines, c.opts...)
	if err != nil {
		cancel()
		k.logStreams.Delete(streamID)
		return "", fmt.Errorf("open pod log stream: %w", err)
	}

	go func() {
		defer func() {
			if closeErr := reader.Close(); closeErr != nil {
				logger.Default().Warn("close k8s log reader", zap.Error(closeErr))
			}
		}()
		defer cancel()
		defer k.logStreams.Delete(streamID)

		pumpPodLogs(reader, streamID, func(event string, payload any) {
			application.Get().Event.Emit(event, payload)
		})
	}()

	return streamID, nil
}

// podLogMaxBatchBytes 把单个 k8s:log 事件保持在原先单次 Read 的 4KB 量级：前端按事件块数
// （MAX_LOG_CHUNKS）保留日志历史，批太大会放大它的内存占用。
const podLogMaxBatchBytes = 4096

// pumpPodLogs 把日志流读到 EOF/出错为止，攒批后按 k8s:log 事件发给前端；
// 结束时先交付尾部数据，再发 k8s:logerr（非 EOF）与 k8s:logend。
func pumpPodLogs(reader io.Reader, streamID string, emit func(event string, payload any)) {
	batch := streambatch.New(streambatch.DefaultWindow, podLogMaxBatchBytes, func(data []byte) {
		emit("k8s:log:"+streamID, base64.StdEncoding.EncodeToString(data))
	})
	buf := make([]byte, 4096)
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			batch.Add(buf[:n])
		}
		if err != nil {
			batch.Close()
			if err != io.EOF {
				emit("k8s:logerr:"+streamID, err.Error())
			}
			emit("k8s:logend:"+streamID, streamID)
			return
		}
	}
}

func (k *K8s) StopK8sPodLogs(streamID string) {
	if cancel, ok := k.logStreams.LoadAndDelete(streamID); ok {
		cancel.(context.CancelFunc)()
	}
}

func (k *K8s) k8sClientOptions(ctx context.Context, asset *asset_entity.Asset, cfg *asset_entity.K8sConfig) ([]k8spkg.ClientOption, error) {
	opts := make([]k8spkg.ClientOption, 0, 2)
	if cfg.Context != "" {
		opts = append(opts, k8spkg.WithContext(cfg.Context))
	}
	effectiveChain := asset_entity.EffectiveProxyChain(cfg.ProxyChain, asset.SSHTunnelID, cfg.Proxy)
	layers, err := credential_resolver.Default().ResolveProxyChain(ctx, effectiveChain, 5)
	if err != nil {
		return nil, err
	}
	if len(layers) > 0 {
		opts = append(opts, k8spkg.WithDial(func(ctx context.Context, _, address string) (net.Conn, error) {
			return proxychain.Chain{Layers: layers}.Dial(ctx, address)
		}))
		return opts, nil
	}

	switch selectDialSource(asset, cfg, k.pool != nil) {
	case dialTunnel:
		tunnelID := asset.SSHTunnelID
		opts = append(opts, k8spkg.WithDial(func(ctx context.Context, network, address string) (net.Conn, error) {
			client, err := k.pool.Get(ctx, tunnelID)
			if err != nil {
				return nil, fmt.Errorf("get SSH tunnel: %w", err)
			}
			conn, err := client.Dial(network, address)
			if err != nil {
				k.pool.Release(tunnelID)
				return nil, fmt.Errorf("dial K8S API through SSH tunnel: %w", err)
			}
			return &k8sTunnelConn{Conn: conn, pool: k.pool, assetID: tunnelID}, nil
		}))
	case dialProxy:
		// 代理密码入 socksdial 前须明文（与数据库族约定一致）。
		proxy := credential_resolver.Default().DecryptProxyPassword(cfg.Proxy)
		opts = append(opts, k8spkg.WithDial(func(ctx context.Context, _, address string) (net.Conn, error) {
			return socksdial.Dial(ctx, proxy, address)
		}))
	}
	return opts, nil
}

// dialSource 决定 K8S client 的底层拨号方式。
type dialSource int

const (
	dialNone dialSource = iota
	dialTunnel
	dialProxy
)

// selectDialSource 镜像 entity「SSH 隧道与 SOCKS5 代理互斥、隧道优先」约定：
// 配了隧道且连接池可用 → 隧道；否则未配隧道且配了代理 → 代理；其余直连。
func selectDialSource(asset *asset_entity.Asset, cfg *asset_entity.K8sConfig, poolAvailable bool) dialSource {
	if asset.SSHTunnelID != 0 && poolAvailable {
		return dialTunnel
	}
	if asset.SSHTunnelID == 0 && cfg.Proxy != nil {
		return dialProxy
	}
	return dialNone
}

type k8sTunnelConn struct {
	net.Conn
	pool    *sshpool.Pool
	assetID int64
	once    sync.Once
}

func (c *k8sTunnelConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { c.pool.Release(c.assetID) })
	return err
}

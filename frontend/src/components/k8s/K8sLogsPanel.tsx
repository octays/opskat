import { useCallback, useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { ScrollText, Square, Play, Download, Search } from "lucide-react";
import { toast } from "sonner";
import { StartK8sPodLogs } from "@clients/k8s";
import { StopK8sPodLogs } from "@clients/k8s";
import { SelectTableExportFile, WriteTableExportFile } from "@clients/query";
import { EventsOn, EventsOff } from "@/lib/desktop";
import { K8sSectionCard } from "./K8sSectionCard";
import { K8sLogTerminal, type K8sLogTerminalHandle } from "./K8sLogTerminal";
import { buildLogBufferKey, MAX_LOG_CHUNKS, type LogTabState, type LogTabStateUpdate } from "./k8sLogState";
import { errorMessage } from "@/lib/errorMessage";
import { notifySuccess } from "@/lib/notify";

function base64ToBytes(base64: string): Uint8Array {
  const binary = atob(base64);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes;
}

interface K8sLogsPanelProps {
  assetId: number;
  containers: { name: string }[];
  namespace: string;
  podName: string;
  state: LogTabState;
  onStateChange: (update: LogTabStateUpdate) => void;
  pods?: { name: string }[];
  onSwitchPod?: (podName: string) => void;
}

export function K8sLogsPanel({
  assetId,
  containers,
  namespace,
  podName,
  state,
  onStateChange,
  pods,
  onSwitchPod,
}: K8sLogsPanelProps) {
  const { t } = useTranslation();
  const terminalRef = useRef<K8sLogTerminalHandle>(null);
  const myStreamIDRef = useRef<string | null>(null);
  const eventNamesRef = useRef<{ data: string; err: string; end: string } | null>(null);
  const onStateChangeRef = useRef(onStateChange);
  // Live buffer of the running stream. Chunks land here first; the React state mirror is
  // refreshed at most once per animation frame (and on end / stop / unmount).
  const liveRef = useRef<{ key: string; container: string; tailLines: number; chunks: string[] } | null>(null);
  const frameRef = useRef<number | null>(null);
  const logBuffersRef = useRef(state.logBuffers);
  const activeContainer = state.logContainer || containers[0]?.name || "";
  const logFilter = state.logFilter || "";
  // 事件回调在流开始时注册、闭包捕获不到最新筛选——经 ref 读当前值。
  const logFilterRef = useRef(logFilter);
  // eslint-disable-next-line react-hooks/refs
  onStateChangeRef.current = onStateChange;
  // eslint-disable-next-line react-hooks/refs
  logBuffersRef.current = state.logBuffers;
  // eslint-disable-next-line react-hooks/refs
  logFilterRef.current = logFilter;

  // 筛选态的行缓冲：跨 chunk 的行/多字节字符在流式解码下拼完整再按行过滤。
  const pendingLineRef = useRef("");
  const streamDecoderRef = useRef(new TextDecoder());

  const filterMatches = useCallback((line: string) => {
    const f = logFilterRef.current;
    return !f || line.toLowerCase().includes(f);
  }, []);

  // displayWrite 是写终端的唯一入口：无筛选时原样透传字节；有筛选时按行
  // 过滤后只写匹配行（\r 保留在行尾）。
  const displayWrite = useCallback(
    (bytes: Uint8Array) => {
      if (bytes.length === 0) return;
      if (!logFilterRef.current) {
        terminalRef.current?.write(bytes);
        return;
      }
      pendingLineRef.current += streamDecoderRef.current.decode(bytes, { stream: true });
      const lines = pendingLineRef.current.split("\n");
      pendingLineRef.current = lines.pop() ?? "";
      for (const line of lines) {
        if (filterMatches(line)) terminalRef.current?.write(new TextEncoder().encode(line + "\n"));
      }
    },
    [filterMatches]
  );

  // collectText 取当前缓冲的完整文本（live 优先于 state 镜像），一次性解码，
  // 跨 chunk 的多字节字符不丢。
  const collectText = useCallback(() => {
    const bufferKey = buildLogBufferKey(podName, activeContainer, state.logTailLines);
    const chunks =
      liveRef.current?.key === bufferKey ? liveRef.current.chunks : logBuffersRef.current?.[bufferKey]?.chunks || [];
    const parts = chunks.map(base64ToBytes);
    let total = 0;
    for (const p of parts) total += p.length;
    const bytes = new Uint8Array(total);
    let offset = 0;
    for (const p of parts) {
      bytes.set(p, offset);
      offset += p.length;
    }
    return new TextDecoder().decode(bytes);
  }, [podName, activeContainer, state.logTailLines]);

  // filteredText 是筛选后的完整文本（下载用）：完整行过滤（保留行尾换行）+
  // 尾部未结行单独判定。
  const filteredText = useCallback(() => {
    const text = collectText();
    if (!logFilterRef.current) return text;
    const endsWithNewline = text.endsWith("\n");
    const lines = text.split("\n");
    const pending = lines.pop() ?? "";
    const matched = lines.filter(filterMatches).map((l) => l + "\n");
    if (!endsWithNewline && filterMatches(pending)) matched.push(pending);
    return matched.join("");
  }, [collectText, filterMatches]);

  const offEvents = useCallback(() => {
    const names = eventNamesRef.current;
    if (!names) return;
    EventsOff(names.data);
    EventsOff(names.err);
    EventsOff(names.end);
    eventNamesRef.current = null;
  }, []);

  const flushLive = useCallback((final = false) => {
    if (frameRef.current !== null) {
      cancelAnimationFrame(frameRef.current);
      frameRef.current = null;
    }
    const live = liveRef.current;
    if (!live) return;
    if (final) liveRef.current = null;
    const snapshot = live.chunks.slice();
    onStateChangeRef.current((prev) => ({
      ...prev,
      logBuffers: {
        ...(prev.logBuffers || {}),
        [live.key]: { container: live.container, tailLines: live.tailLines, chunks: snapshot },
      },
    }));
  }, []);

  const stop = useCallback(() => {
    flushLive(true);
    if (myStreamIDRef.current) {
      StopK8sPodLogs(myStreamIDRef.current);
      myStreamIDRef.current = null;
    }
    offEvents();
    onStateChangeRef.current({ logStreamID: null });
  }, [offEvents, flushLive]);

  const start = useCallback(() => {
    stop();
    terminalRef.current?.clear();
    pendingLineRef.current = "";
    streamDecoderRef.current = new TextDecoder();
    const bufferKey = buildLogBufferKey(podName, activeContainer, state.logTailLines);
    liveRef.current = { key: bufferKey, container: activeContainer, tailLines: state.logTailLines, chunks: [] };
    onStateChangeRef.current((prev) => ({
      ...prev,
      logError: null,
      logBuffers: {
        ...(prev.logBuffers || {}),
        [bufferKey]: {
          container: activeContainer,
          tailLines: state.logTailLines,
          chunks: [],
        },
      },
    }));

    StartK8sPodLogs(assetId, namespace, podName, activeContainer, state.logTailLines)
      .then((streamID: string) => {
        myStreamIDRef.current = streamID;
        onStateChangeRef.current({ logStreamID: streamID });

        const dataEvent = "k8s:log:" + streamID;
        const errEvent = "k8s:logerr:" + streamID;
        const endEvent = "k8s:logend:" + streamID;
        eventNamesRef.current = { data: dataEvent, err: errEvent, end: endEvent };

        EventsOn(dataEvent, (data: string) => {
          if (myStreamIDRef.current !== streamID) return;
          displayWrite(base64ToBytes(data));
          const live = liveRef.current;
          if (!live || live.key !== bufferKey) return;
          live.chunks.push(data);
          if (live.chunks.length > MAX_LOG_CHUNKS) live.chunks.splice(0, live.chunks.length - MAX_LOG_CHUNKS);
          if (frameRef.current === null) {
            frameRef.current = requestAnimationFrame(() => {
              frameRef.current = null;
              flushLive();
            });
          }
        });

        EventsOn(errEvent, (err: string) => {
          if (myStreamIDRef.current !== streamID) return;
          if (err === "context canceled" || err.includes("context canceled")) return;
          onStateChangeRef.current({ logError: err });
        });

        EventsOn(endEvent, () => {
          if (myStreamIDRef.current !== streamID) return;
          myStreamIDRef.current = null;
          flushLive(true);
          onStateChangeRef.current({ logStreamID: null });
          offEvents();
        });
      })
      .catch((e: unknown) => {
        onStateChangeRef.current({ logError: errorMessage(e) });
      });
  }, [activeContainer, assetId, namespace, podName, state.logTailLines, stop, offEvents, flushLive, displayWrite]);

  useEffect(() => {
    return () => {
      flushLive(true);
      if (myStreamIDRef.current) {
        StopK8sPodLogs(myStreamIDRef.current);
        myStreamIDRef.current = null;
      }
      offEvents();
    };
  }, [offEvents, flushLive]);

  // 容器/Pod/尾部行数变化：换缓冲源，停掉进行中的流，重放新缓冲（按当前筛选）。
  useEffect(() => {
    flushLive(true);
    if (myStreamIDRef.current) {
      StopK8sPodLogs(myStreamIDRef.current);
      myStreamIDRef.current = null;
      onStateChangeRef.current({ logStreamID: null });
    }
    terminalRef.current?.clear();
    pendingLineRef.current = "";
    streamDecoderRef.current = new TextDecoder();
    displayWrite(new TextEncoder().encode(collectText()));
    // eslint-disable-next-line react-hooks/exhaustive-deps -- displayWrite/collectText 依赖的筛选值经 ref 读取
  }, [activeContainer, podName, state.logTailLines, flushLive]);

  // 筛选变化：不打断进行中的流，只重放当前缓冲；流式新数据经 displayWrite 增量过滤。
  useEffect(() => {
    terminalRef.current?.clear();
    pendingLineRef.current = "";
    streamDecoderRef.current = new TextDecoder();
    displayWrite(new TextEncoder().encode(collectText()));
    // eslint-disable-next-line react-hooks/exhaustive-deps -- 仅随筛选重放；缓冲源变化由上面的 effect 负责
  }, [logFilter]);

  // 下载当前筛选视图：保存对话框 + 写文件复用查询导出的通用保存对。
  const download = useCallback(async () => {
    try {
      const path = await SelectTableExportFile(`${podName}-${activeContainer || "pod"}.log`, "Log Files", "*.log");
      if (!path) return;
      await WriteTableExportFile(path, filteredText(), { encoding: "utf-8", append: false });
      notifySuccess(t("asset.k8sLogsDownloaded"));
    } catch (e: unknown) {
      toast.error(errorMessage(e));
    }
  }, [podName, activeContainer, filteredText, t]);

  return (
    <K8sSectionCard className="flex flex-col h-full">
      <div className="flex items-center justify-between mb-3">
        <h4 className="text-xs font-semibold uppercase tracking-wider text-muted-foreground flex items-center gap-1.5">
          <ScrollText className="h-3.5 w-3.5" />
          {t("asset.k8sPodLogs")}
        </h4>
        <div className="flex items-center gap-2">
          {containers.length > 1 && (
            <select
              className="h-7 rounded-md border bg-background px-2 text-xs"
              value={activeContainer}
              onChange={(e) => {
                const container = e.target.value;
                onStateChange({ logContainer: container });
                if (state.logStreamID) {
                  stop();
                  // 注意：这里不自动 start，让用户手动点击开始
                }
              }}
              disabled={!!state.logStreamID}
            >
              {containers.map((c) => (
                <option key={c.name} value={c.name}>
                  {c.name}
                </option>
              ))}
            </select>
          )}
          <input
            type="number"
            className="h-7 w-16 rounded-md border bg-background px-2 text-xs"
            value={state.logTailLines}
            onChange={(e) => onStateChange({ logTailLines: Number(e.target.value) })}
            disabled={!!state.logStreamID}
            min={1}
            max={10000}
            title={t("asset.k8sPodLogsTailLines")}
          />
          <div className="relative">
            <Search className="absolute left-2 top-1/2 h-3 w-3 -translate-y-1/2 text-muted-foreground" />
            <input
              className="h-7 w-40 rounded-md border bg-background pl-7 pr-2 text-xs"
              placeholder={t("asset.k8sLogsFilter")}
              title={t("asset.k8sLogsFilter")}
              value={logFilter}
              onChange={(e) => onStateChange({ logFilter: e.target.value })}
            />
          </div>
          <button
            onClick={() => void download()}
            className="inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1.5 text-xs hover:bg-muted"
            title={t("asset.k8sLogsDownload")}
          >
            <Download className="h-3 w-3" />
          </button>
          {state.logStreamID ? (
            <button
              onClick={stop}
              className="inline-flex items-center gap-1.5 rounded-md border border-destructive/50 px-3 py-1.5 text-xs text-destructive hover:bg-destructive/10"
            >
              <Square className="h-3 w-3" />
              {t("asset.k8sPodLogsStop")}
            </button>
          ) : (
            <button
              onClick={start}
              className="inline-flex items-center gap-1.5 rounded-md border border-primary/50 px-3 py-1.5 text-xs text-primary hover:bg-primary/10"
            >
              <Play className="h-3 w-3" />
              {t("asset.k8sPodLogsStart")}
            </button>
          )}
        </div>
      </div>
      {pods && pods.length > 0 && onSwitchPod && (
        <div className="flex items-center gap-2 mb-3">
          <span className="text-xs text-muted-foreground">Pod:</span>
          <select
            className="h-7 rounded-md border bg-background px-2 text-xs flex-1 min-w-0"
            value={podName}
            onChange={(e) => {
              const newPod = e.target.value;
              if (newPod !== podName) {
                stop();
                onSwitchPod(newPod);
              }
            }}
          >
            {pods.map((p) => (
              <option key={p.name} value={p.name}>
                {p.name}
              </option>
            ))}
          </select>
        </div>
      )}
      {state.logError && (
        <div className="rounded-lg border border-destructive/50 bg-destructive/10 p-3 text-sm text-destructive mb-3">
          {t("asset.k8sPodLogsError")}: {state.logError}
        </div>
      )}
      <K8sLogTerminal ref={terminalRef} />
    </K8sSectionCard>
  );
}

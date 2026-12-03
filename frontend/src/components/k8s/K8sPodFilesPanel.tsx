import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { ChevronDown, ChevronRight, Download, FolderUp, X } from "lucide-react";
import { EventsOff, EventsOn } from "@/lib/desktop";
import { K8sCancelTransfer, K8sPodFileDownload, K8sPodFileUpload } from "@clients/k8s";
import { Button, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@opskat/ui";
import { K8sSectionCard } from "./K8sSectionCard";
import { errorMessage } from "@/lib/errorMessage";
import { formatBytes, formatSpeed } from "@/lib/formatBytes";

export interface K8sPodFilesPanelProps {
  assetId: number;
  namespace: string;
  podName: string;
  containers: { name: string }[];
}

interface TransferView {
  id: string;
  subject: string;
  status: "progress" | "done" | "error" | "cancelled";
  bytesDone: number;
  bytesTotal: number;
  speed: number;
  error?: string;
}

interface ProgressPayload {
  currentFile?: string;
  status?: string;
  bytesDone?: number;
  bytesTotal?: number;
  speed?: number;
  error?: string;
}

/**
 * Pod 容器文件上传/下载（kubectl cp 同款：容器内 tar 流），作为 Pod 详情页里
 * 与事件/条件/标签并列的可折叠区块，不再开单独 tab。路径手输——容器文件系统
 * 没有列表接口，完整浏览器不在本切片范围。传输进度条监听
 * transfer:progress:<id>，与 SFTP/OSS 同一事件协议；折叠不中断传输，关闭
 * Pod 详情 tab 才取消（卸载即用户放弃这批传输）。
 */
export function K8sPodFilesPanel({ assetId, namespace, podName, containers }: K8sPodFilesPanelProps) {
  const { t } = useTranslation();
  const [collapsed, setCollapsed] = useState(true);
  const [container, setContainer] = useState(containers[0]?.name || "");
  const [remotePath, setRemotePath] = useState("");
  // 默认 /tmp：容器根目录普遍不可写，直接给 / 首传就是 Permission denied。
  const [remoteDir, setRemoteDir] = useState("/tmp");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [transfers, setTransfers] = useState<TransferView[]>([]);

  const track = useCallback((id: string, subject: string) => {
    const initial: TransferView = { id, subject, status: "progress", bytesDone: 0, bytesTotal: 0, speed: 0 };
    setTransfers((prev) => [initial, ...prev].slice(0, 20));
    const eventName = `transfer:progress:${id}`;
    EventsOn(eventName, (p: ProgressPayload) => {
      setTransfers((prev) =>
        prev.map((tr) =>
          tr.id === id
            ? {
                ...tr,
                status: (p.status as TransferView["status"]) || "progress",
                bytesDone: p.bytesDone ?? tr.bytesDone,
                bytesTotal: p.bytesTotal ?? tr.bytesTotal,
                speed: p.speed ?? tr.speed,
                error: p.error,
              }
            : tr
        )
      );
      if (p.status && p.status !== "progress") {
        EventsOff(eventName);
      }
    });
  }, []);

  // 卸载时取消仍在进行的传输（Pod 详情 tab 关闭即用户放弃这批传输；切内 tab
  // 时详情页常挂隐藏，不会触发这里）。
  useEffect(() => {
    return () => {
      setTransfers((prev) => {
        for (const tr of prev) {
          if (tr.status === "progress") K8sCancelTransfer(tr.id).catch(() => undefined);
        }
        return prev;
      });
    };
  }, []);

  const download = async () => {
    const p = remotePath.trim();
    if (!container || !p) return;
    setBusy(true);
    setError(null);
    try {
      const id = await K8sPodFileDownload(assetId, namespace, podName, container, p);
      if (id) track(id, p);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  const upload = async () => {
    const dir = remoteDir.trim() || "/";
    if (!container) return;
    setBusy(true);
    setError(null);
    try {
      const id = await K8sPodFileUpload(assetId, namespace, podName, container, dir);
      if (id) track(id, `${dir}/ …`);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  const progressCount = transfers.filter((tr) => tr.status === "progress").length;

  return (
    <K8sSectionCard>
      <button
        className="flex items-center justify-between w-full text-xs font-semibold uppercase tracking-wider text-muted-foreground"
        onClick={() => setCollapsed((v) => !v)}
      >
        <span className="flex items-center gap-1.5">
          {collapsed ? <ChevronRight className="h-3.5 w-3.5" /> : <ChevronDown className="h-3.5 w-3.5" />}
          {t("asset.k8sPodFiles")}
        </span>
        {progressCount > 0 && (
          <span className="text-[11px] font-medium normal-case tracking-normal">
            {t("asset.k8sTransferStatus.progress")} ×{progressCount}
          </span>
        )}
      </button>
      {!collapsed && (
        <div className="mt-3 space-y-3">
          <div className="flex items-center gap-2">
            <Select value={container} onValueChange={setContainer}>
              <SelectTrigger className="h-8 w-52 text-xs">
                <SelectValue placeholder={t("asset.k8sContainer")} />
              </SelectTrigger>
              <SelectContent>
                {containers.map((c) => (
                  <SelectItem key={c.name} value={c.name} className="text-xs">
                    {c.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>

          <div className="grid gap-3 md:grid-cols-2">
            <div className="rounded-md border p-3">
              <div className="mb-2 flex items-center gap-1.5 text-xs font-medium">
                <Download className="h-3.5 w-3.5" />
                {t("asset.k8sFileDownload")}
              </div>
              <Input
                className="h-8 text-xs"
                placeholder="/var/log/app.log"
                value={remotePath}
                onChange={(e) => setRemotePath(e.target.value)}
              />
              <Button
                className="mt-2 h-7 w-full text-xs"
                disabled={busy || !remotePath.trim()}
                onClick={() => void download()}
              >
                {t("asset.k8sFileDownloadAction")}
              </Button>
            </div>
            <div className="rounded-md border p-3">
              <div className="mb-2 flex items-center gap-1.5 text-xs font-medium">
                <FolderUp className="h-3.5 w-3.5" />
                {t("asset.k8sFileUpload")}
              </div>
              <Input
                className="h-8 text-xs"
                placeholder="/tmp"
                value={remoteDir}
                onChange={(e) => setRemoteDir(e.target.value)}
              />
              <Button className="mt-2 h-7 w-full text-xs" disabled={busy} onClick={() => void upload()}>
                {t("asset.k8sFileUploadAction")}
              </Button>
            </div>
          </div>
          <p className="text-[11px] text-muted-foreground">{t("asset.k8sFileTarHint")}</p>
          {error && <p className="text-xs text-destructive">{error}</p>}

          {transfers.length > 0 && (
            <div className="mt-1 space-y-1.5">
              {transfers.map((tr) => (
                <div key={tr.id}>
                  <div className="flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs">
                    <span className="min-w-0 flex-1 truncate font-mono">{tr.subject}</span>
                    <span
                      className={`shrink-0 whitespace-nowrap text-right tabular-nums ${
                        tr.status === "error" ? "text-destructive" : "text-muted-foreground"
                      }`}
                    >
                      {tr.status === "progress" && tr.bytesTotal > 0
                        ? `${Math.round((tr.bytesDone / tr.bytesTotal) * 100)}% · ${formatBytes(tr.bytesDone)} / ${formatBytes(tr.bytesTotal)}${tr.speed > 0 ? ` · ${formatSpeed(tr.speed)}` : ""}`
                        : tr.status === "progress"
                          ? `${formatBytes(tr.bytesDone)}${tr.speed > 0 ? ` · ${formatSpeed(tr.speed)}` : ""}`
                          : t(`asset.k8sTransferStatus.${tr.status}`)}
                    </span>
                    {tr.status === "progress" ? (
                      <button
                        className="rounded p-0.5 hover:bg-muted"
                        title={t("action.cancel")}
                        onClick={() => {
                          void K8sCancelTransfer(tr.id);
                          setTransfers((prev) => prev.filter((x) => x.id !== tr.id));
                        }}
                      >
                        <X className="h-3 w-3" />
                      </button>
                    ) : (
                      <button
                        className="rounded p-0.5 hover:bg-muted"
                        onClick={() => setTransfers((prev) => prev.filter((x) => x.id !== tr.id))}
                      >
                        <X className="h-3 w-3" />
                      </button>
                    )}
                  </div>
                  {tr.status === "progress" && (
                    /* 上传总量已知 → 确定性进度条；下载 tar 流总量未知 → 不确定滑动条 + 实时字节 */
                    <div className="mt-1 h-1 w-full overflow-hidden rounded-full bg-muted">
                      {tr.bytesTotal > 0 ? (
                        <div
                          className="h-full rounded-full bg-primary transition-[width] duration-300"
                          style={{ width: `${Math.min(100, Math.round((tr.bytesDone / tr.bytesTotal) * 100))}%` }}
                        />
                      ) : (
                        <div className="h-full w-1/3 rounded-full bg-primary animate-indeterminate-progress motion-reduce:w-full motion-reduce:animate-none" />
                      )}
                    </div>
                  )}
                  {tr.status === "error" && tr.error && (
                    <p className="mt-1 break-all rounded-md border border-destructive/40 bg-destructive/5 px-2.5 py-1.5 text-[11px] leading-relaxed text-destructive">
                      {tr.error}
                    </p>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </K8sSectionCard>
  );
}

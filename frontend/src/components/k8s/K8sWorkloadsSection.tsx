import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { ChevronDown, ChevronRight, Loader2, RotateCw } from "lucide-react";
import { GetK8sNamespaceWorkloads, RestartK8sWorkload } from "@clients/k8s";
import type { WorkloadListItem } from "./cluster/types";
import { errorMessage } from "@/lib/errorMessage";
import { notifySuccess } from "@/lib/notify";
import { toast } from "sonner";

export interface K8sWorkloadsSectionProps {
  assetId: number;
  namespace: string;
  kind: string;
  /** 打开 Pod 详情 tab（chip 展开态传入；无则 pod 行不可点）。 */
  onOpenPod?: (ns: string, podName: string) => void;
}

/**
 * Job/CronJob/DaemonSet/StatefulSet 的通用列表：加载一次、按需刷新；行内展开
 * 该工作负载匹配的 Pod（点 Pod 打开详情）。四类共用同一形态（后端
 * WorkloadListItem），与 pods/deployments 的专属分支解耦。
 */
export function K8sWorkloadsSection({ assetId, namespace, kind, onOpenPod }: K8sWorkloadsSectionProps) {
  const { t } = useTranslation();
  const [items, setItems] = useState<WorkloadListItem[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [expanded, setExpanded] = useState<Set<string>>(new Set());

  const retry = () => {
    setError(null);
    setItems(null);
    GetK8sNamespaceWorkloads(assetId, namespace, kind)
      .then((result: string) => {
        setItems(JSON.parse(result) as WorkloadListItem[]);
      })
      .catch((e: unknown) => {
        setError(errorMessage(e));
      });
  };

  // 按 (assetId, namespace, kind) 重建：key 变化即重置为加载态（组件由父层以
  // key={kind:ns} 挂载，状态重置交给 remount，effect 只负责首载与手动重试）。
  useEffect(() => {
    GetK8sNamespaceWorkloads(assetId, namespace, kind)
      .then((result: string) => {
        setItems(JSON.parse(result) as WorkloadListItem[]);
      })
      .catch((e: unknown) => {
        setError(errorMessage(e));
      });
  }, [assetId, namespace, kind]);

  if (error) {
    return (
      <div className="px-2 py-1 text-xs text-destructive">
        {error}
        <button className="ml-2 underline" onClick={retry}>
          {t("action.retry")}
        </button>
      </div>
    );
  }
  if (!items) {
    return (
      <div className="flex items-center gap-1.5 px-3 py-1.5 text-xs text-muted-foreground">
        <Loader2 className="h-3 w-3 animate-spin" />
        {t("common.loading")}
      </div>
    );
  }

  const toggle = (name: string) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(name)) next.delete(name);
      else next.add(name);
      return next;
    });
  };

  return (
    <div className="space-y-0.5 pb-1">
      {items.length === 0 && <div className="px-3 py-1 text-xs text-muted-foreground">{t("common.empty")}</div>}
      {items.map((w) => (
        <div key={w.name}>
          <div
            className="flex items-center gap-1.5 rounded-md px-2 py-1 text-xs hover:bg-muted/50 cursor-pointer"
            onClick={() => w.pods && w.pods.length > 0 && toggle(w.name)}
          >
            {(kind === "daemonsets" || kind === "statefulsets") && (
              <button
                className="rounded p-0.5 hover:bg-accent hover:text-accent-foreground"
                title={t("asset.k8sRestart")}
                onClick={(e) => {
                  e.stopPropagation();
                  if (!window.confirm(t("asset.k8sRestartConfirm", { name: w.name }))) return;
                  RestartK8sWorkload(assetId, namespace, kind, w.name)
                    .then(() => notifySuccess(t("asset.k8sRestarted", { name: w.name })))
                    .catch((err: unknown) => toast.error(errorMessage(err)));
                }}
              >
                <RotateCw className="h-3 w-3" />
              </button>
            )}
            {w.pods && w.pods.length > 0 ? (
              expanded.has(w.name) ? (
                <ChevronDown className="h-3 w-3 shrink-0 text-muted-foreground" />
              ) : (
                <ChevronRight className="h-3 w-3 shrink-0 text-muted-foreground" />
              )
            ) : (
              <span className="w-3" />
            )}
            <span className="min-w-0 flex-1 truncate font-mono">{w.name}</span>
            {w.detail && <span className="shrink-0 text-[11px] text-muted-foreground">{w.detail}</span>}
            <span className="shrink-0 font-mono text-[11px] tabular-nums">{w.ready}</span>
            <span className="shrink-0 text-[11px] text-muted-foreground">{w.age}</span>
          </div>
          {expanded.has(w.name) &&
            w.pods?.map((pod) => (
              <div
                key={pod.name}
                className="ml-8 flex items-center gap-1.5 rounded-md px-2 py-0.5 text-[11px] hover:bg-muted/50 cursor-pointer"
                onClick={() => onOpenPod?.(namespace, pod.name)}
              >
                <span
                  className={`size-1.5 shrink-0 rounded-full ${pod.status === "Running" ? "bg-success" : "bg-warning"}`}
                />
                <span className="min-w-0 flex-1 truncate font-mono">{pod.name}</span>
                <span className="shrink-0 text-muted-foreground">{pod.status}</span>
              </div>
            ))}
        </div>
      ))}
    </div>
  );
}

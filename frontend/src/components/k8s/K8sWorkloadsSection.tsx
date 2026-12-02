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
 * Job/CronJob/DaemonSet/StatefulSet 的通用树状列表。层级由后端按
 * ownerReferences 还原：CronJob → Job → Pod 三层，DaemonSet/StatefulSet →
 * Pod 两层；行上的展开箭头按是否有子层出现。点 Pod 打开详情。
 */
export function K8sWorkloadsSection({ assetId, namespace, kind, onOpenPod }: K8sWorkloadsSectionProps) {
  const { t } = useTranslation();
  const [items, setItems] = useState<WorkloadListItem[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [expanded, setExpanded] = useState<Set<string>>(new Set());

  const fetchList = () =>
    GetK8sNamespaceWorkloads(assetId, namespace, kind).then((result: string) => {
      setItems(JSON.parse(result) as WorkloadListItem[]);
    });

  const retry = () => {
    setError(null);
    setItems(null);
    fetchList().catch((e: unknown) => setError(errorMessage(e)));
  };

  // 按 (assetId, namespace, kind) 首载；组件由父层以稳定 key 挂载，切换即 remount。
  useEffect(() => {
    fetchList().catch((e: unknown) => setError(errorMessage(e)));
    // eslint-disable-next-line react-hooks/exhaustive-deps -- 首载语义，重试走 retry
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

  const toggle = (key: string) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  const restart = (w: WorkloadListItem) => {
    if (!window.confirm(t("asset.k8sRestartConfirm", { name: w.name }))) return;
    RestartK8sWorkload(assetId, namespace, kind, w.name)
      .then(() => notifySuccess(t("asset.k8sRestarted", { name: w.name })))
      .catch((err: unknown) => toast.error(errorMessage(err)));
  };

  const childCount = (w: WorkloadListItem) => (w.pods?.length || 0) + (w.jobs?.length || 0);

  const renderRow = (w: WorkloadListItem, depth: number, expandKey: string) => {
    const hasChildren = childCount(w) > 0;
    const open = expanded.has(expandKey);
    return (
      <div key={expandKey}>
        <div
          className="flex items-center gap-1.5 rounded-md px-2 py-1 text-xs hover:bg-muted/50 cursor-pointer"
          style={{ paddingLeft: `${8 + depth * 14}px` }}
          onClick={() => hasChildren && toggle(expandKey)}
        >
          {hasChildren ? (
            open ? (
              <ChevronDown className="h-3 w-3 shrink-0 text-muted-foreground" />
            ) : (
              <ChevronRight className="h-3 w-3 shrink-0 text-muted-foreground" />
            )
          ) : (
            <span className="w-3 shrink-0" />
          )}
          <span className="min-w-0 flex-1 truncate font-mono">{w.name}</span>
          {w.detail && <span className="shrink-0 text-[11px] text-muted-foreground">{w.detail}</span>}
          <span className="shrink-0 font-mono text-[11px] tabular-nums">{w.ready}</span>
          <span className="shrink-0 text-[11px] text-muted-foreground">{w.age}</span>
          {(kind === "daemonsets" || kind === "statefulsets") && depth === 0 && (
            <button
              className="rounded p-0.5 hover:bg-accent hover:text-accent-foreground"
              title={t("asset.k8sRestart")}
              onClick={(e) => {
                e.stopPropagation();
                restart(w);
              }}
            >
              <RotateCw className="h-3 w-3" />
            </button>
          )}
        </div>
        {open && (
          <div>
            {w.jobs?.map((job) => renderRow(job, depth + 1, `${expandKey}/job:${job.name}`))}
            {w.pods?.map((pod) => (
              <div
                key={`${expandKey}/pod:${pod.name}`}
                className="flex items-center gap-1.5 rounded-md px-2 py-0.5 text-[11px] hover:bg-muted/50 cursor-pointer"
                style={{ paddingLeft: `${8 + (depth + 1) * 14}px` }}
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
        )}
      </div>
    );
  };

  return (
    <div className="space-y-0.5 pb-1">
      {items.length === 0 && <div className="px-3 py-1 text-xs text-muted-foreground">{t("common.empty")}</div>}
      {items.map((w) => renderRow(w, 0, w.name))}
    </div>
  );
}

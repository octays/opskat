import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { ChevronDown, ChevronRight, Loader2, RotateCw, ScrollText } from "lucide-react";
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
  /** 打开日志 tab（与 Deployment 行为一致，由页面层注入 openLogTab）。 */
  onOpenLogs?: (ns: string, podName: string) => void;
}

/**
 * Job/CronJob/DaemonSet/StatefulSet 的通用树状列表。层级由后端按
 * ownerReferences 还原：CronJob → Job → Pod 三层，DaemonSet/StatefulSet →
 * Pod 两层。行样式与 Deployments 分支一致：搜索框、行内日志/重启按钮、
 * Pod 行状态点与 ml-auto 刷新按钮、空态文案，视觉上无缝混排。
 */
export function K8sWorkloadsSection({ assetId, namespace, kind, onOpenPod, onOpenLogs }: K8sWorkloadsSectionProps) {
  const { t } = useTranslation();
  const [items, setItems] = useState<WorkloadListItem[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [expanded, setExpanded] = useState<Set<string>>(new Set());
  const [search, setSearch] = useState("");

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
      <div className="flex items-start gap-1 pl-12 pr-2 py-1 text-xs text-destructive cursor-pointer" title={error}>
        <span className="flex-1 truncate">{error}</span>
        <button className="underline" onClick={retry}>
          {t("action.retry")}
        </button>
      </div>
    );
  }
  if (!items) {
    return (
      <div className="flex items-center gap-1.5 pl-12 pr-2 py-1 text-xs text-muted-foreground">
        <Loader2 className="h-3 w-3 animate-spin" />
        {t("common.loading")}
      </div>
    );
  }

  const query = search.trim().toLowerCase();
  const matches = (w: WorkloadListItem) => w.name.toLowerCase().includes(query);
  const visible = query ? items.filter(matches) : items;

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

  const openLogs = (firstPod: string) => {
    if (!firstPod) return;
    onOpenLogs?.(namespace, firstPod);
  };

  const childCount = (w: WorkloadListItem) => (w.pods?.length || 0) + (w.jobs?.length || 0);

  const renderRow = (w: WorkloadListItem, depth: number, expandKey: string) => {
    const hasChildren = childCount(w) > 0;
    const open = expanded.has(expandKey);
    const firstPod = w.pods?.[0]?.name || w.jobs?.[0]?.pods?.[0]?.name || "";
    return (
      <div key={expandKey}>
        <div
          className="flex items-center gap-1.5 pl-12 pr-2 py-1 rounded-md text-xs cursor-pointer hover:bg-muted/50"
          style={{ paddingLeft: `${48 + depth * 32}px` }}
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
          <span className="w-1.5 h-1.5 rounded-full bg-info shrink-0" />
          <span className="truncate">{w.name}</span>
          <span className="ml-auto text-[11px] text-muted-foreground">{w.ready}</span>
          {(kind === "daemonsets" || kind === "statefulsets") && depth === 0 && (
            <button
              className="ml-1 inline-flex items-center gap-1 rounded-sm hover:bg-muted-foreground/20 px-1 py-0.5 text-muted-foreground"
              onClick={(e) => {
                e.stopPropagation();
                restart(w);
              }}
              title={t("asset.k8sRestart")}
            >
              <RotateCw className="h-3 w-3" />
            </button>
          )}
          <button
            className="ml-1 inline-flex items-center gap-1 rounded-sm hover:bg-muted-foreground/20 px-1 py-0.5 text-muted-foreground"
            onClick={(e) => {
              e.stopPropagation();
              openLogs(firstPod);
            }}
            title={t("asset.k8sPodLogs")}
          >
            <ScrollText className="h-3 w-3" />
          </button>
        </div>
        {open && (
          <>
            {w.jobs?.length === 0 && w.pods?.length === 0 && (
              <div
                className="flex items-center gap-1.5 pl-20 pr-2 py-1 text-xs text-muted-foreground"
                style={{ paddingLeft: `${80 + depth * 32}px` }}
              >
                {t("asset.k8sNoPods")}
              </div>
            )}
            {w.jobs?.map((job) => renderRow(job, depth + 1, `${expandKey}/job:${job.name}`))}
            {w.pods?.map((pod) => (
              <div
                key={`${expandKey}/pod:${pod.name}`}
                className={`flex items-center gap-1.5 pl-20 pr-2 py-1 rounded-md text-xs cursor-pointer ml-1 hover:bg-muted/50`}
                style={{ paddingLeft: `${80 + depth * 32}px` }}
                onClick={() => onOpenPod?.(namespace, pod.name)}
              >
                <span
                  className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                    pod.status === "Running" ? "bg-success" : pod.status === "Pending" ? "bg-warning" : "bg-destructive"
                  }`}
                />
                <span className="truncate">{pod.name}</span>
                <span className="ml-auto text-[11px] text-muted-foreground">{pod.status}</span>
              </div>
            ))}
          </>
        )}
      </div>
    );
  };

  return (
    <div className="ml-3">
      <input
        className="mb-1 w-40 rounded-md border bg-background px-2 py-0.5 text-[11px] outline-none focus:ring-1 focus:ring-ring/40"
        placeholder={t("asset.search")}
        value={search}
        onChange={(e) => setSearch(e.target.value)}
      />
      <div className="space-y-0.5">
        {visible.length === 0 && (
          <div className="flex items-center gap-1.5 pl-12 pr-2 py-1 text-xs text-muted-foreground">
            {t("common.empty")}
          </div>
        )}
        {visible.map((w) => renderRow(w, 0, w.name))}
      </div>
    </div>
  );
}

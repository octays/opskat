import { CalendarClock, Circle, Container, FileText, Grid3X3, Key, Layers2, Repeat } from "lucide-react";
import type { ResourceTypeDef } from "./types";

export const RESOURCE_TYPES: ResourceTypeDef[] = [
  { key: "pods", labelKey: "asset.k8sPods", icon: Circle },
  { key: "deployments", labelKey: "asset.k8sDeployments", icon: Grid3X3 },
  { key: "services", labelKey: "asset.k8sServices", icon: Container },
  { key: "config_maps", labelKey: "asset.k8sConfigMaps", icon: FileText },
  { key: "secrets", labelKey: "asset.k8sSecrets", icon: Key },
  { key: "jobs", labelKey: "asset.k8sJobs", icon: CalendarClock },
  { key: "cronjobs", labelKey: "asset.k8sCronJobs", icon: Repeat },
  { key: "daemonsets", labelKey: "asset.k8sDaemonSets", icon: Layers2 },
  { key: "statefulsets", labelKey: "asset.k8sStatefulSets", icon: Grid3X3 },
];

/** 新增四类工作负载的 key 集合（WorkloadKind 联合的运行时形式）。 */
export const WORKLOAD_KINDS = ["jobs", "cronjobs", "daemonsets", "statefulsets"] as const;

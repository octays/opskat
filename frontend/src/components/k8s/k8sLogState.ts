export const MAX_LOG_CHUNKS = 2000;

export interface LogBufferState {
  container: string;
  tailLines: number;
  chunks: string[];
}

export interface LogTabState {
  logStreamID: string | null;
  logContainer: string;
  logTailLines: number;
  logError: string | null;
  // 日志行筛选（不区分大小写的子串，空串不过滤）。只影响展示/下载，原始
  // chunk 始终全量进 logBuffers。
  logFilter?: string;
  currentPod?: string;
  logBuffers?: Record<string, LogBufferState>;
}

export type LogTabStateUpdate = Partial<LogTabState> | ((prev: LogTabState) => LogTabState);

export function buildLogBufferKey(podName: string, container: string, tailLines: number) {
  return `${podName}::${container}::${tailLines}`;
}

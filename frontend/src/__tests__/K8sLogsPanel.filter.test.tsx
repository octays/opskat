import { useImperativeHandle, useState, type Ref } from "react";
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { StartK8sPodLogs, StopK8sPodLogs } from "@clients/k8s";
import { SelectTableExportFile, WriteTableExportFile } from "@clients/query";
import { EventsOn } from "@/lib/desktop";
import { K8sLogsPanel } from "@/components/k8s/K8sLogsPanel";
import type { LogTabState, LogTabStateUpdate } from "@/components/k8s/k8sLogState";

const terminalSpies = vi.hoisted(() => ({ clear: vi.fn(), write: vi.fn() }));

vi.mock("@/components/k8s/K8sLogTerminal", () => ({
  K8sLogTerminal: function MockK8sLogTerminal({ ref }: { ref?: Ref<unknown> }) {
    useImperativeHandle(ref, () => ({ clear: terminalSpies.clear, write: terminalSpies.write }));
    return <div data-testid="k8s-log-terminal" />;
  },
}));

/** 终端当前内容 = 最近一次 clear() 之后的全部写入（重放会先 clear）。 */
function writtenText() {
  const clearOrders = terminalSpies.clear.mock.invocationCallOrder;
  const lastClear = clearOrders.length ? Math.max(...clearOrders) : 0;
  return terminalSpies.write.mock.calls
    .filter((_, i) => terminalSpies.write.mock.invocationCallOrder[i]! > lastClear)
    .map((c) => new TextDecoder().decode(c[0] as Uint8Array))
    .join("");
}

// Stands in for K8sClusterPage: owns the log tab state, so a commit here is a page commit.
function PageHarness() {
  const [state, setState] = useState<LogTabState>({
    logStreamID: null,
    logContainer: "main",
    logTailLines: 200,
    logError: null,
    currentPod: "pod-a",
    logBuffers: {},
  });
  const onStateChange = (update: LogTabStateUpdate) =>
    setState((prev) => (typeof update === "function" ? update(prev) : { ...prev, ...update }));
  return (
    <K8sLogsPanel
      assetId={7}
      namespace="default"
      podName="pod-a"
      containers={[{ name: "main" }]}
      state={state}
      onStateChange={onStateChange}
    />
  );
}

describe("K8sLogsPanel 筛选与下载", () => {
  let frames: FrameRequestCallback[];
  const handlers = new Map<string, (payload?: string) => void>();

  beforeEach(() => {
    vi.clearAllMocks();
    terminalSpies.write.mockReset();
    terminalSpies.clear.mockReset();
    handlers.clear();
    frames = [];
    vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => frames.push(cb));
    vi.stubGlobal("cancelAnimationFrame", (id: number) => {
      frames[id - 1] = () => {};
    });
    vi.mocked(StartK8sPodLogs).mockResolvedValue("stream-1" as never);
    vi.mocked(StopK8sPodLogs).mockResolvedValue(undefined as never);
    vi.mocked(SelectTableExportFile).mockResolvedValue("/tmp/pod-a.log" as never);
    vi.mocked(WriteTableExportFile).mockResolvedValue(undefined as never);
    vi.mocked(EventsOn).mockImplementation(((event: string, handler: (payload?: string) => void) => {
      handlers.set(event, handler);
      return vi.fn();
    }) as never);
  });

  afterEach(() => vi.unstubAllGlobals());

  const runFrame = () => {
    const pending = frames;
    frames = [];
    act(() => pending.forEach((cb) => cb(0)));
  };
  const emit = (data: string) => handlers.get("k8s:log:stream-1")!(data);

  async function startStream() {
    render(<PageHarness />);
    await userEvent.setup().click(screen.getByRole("button", { name: /asset\.k8sPodLogsStart/i }));
    await waitFor(() => expect(handlers.has("k8s:log:stream-1")).toBe(true));
    await act(async () => {});
    runFrame();
  }

  it("筛选只显示匹配行：已缓冲内容重放过滤，流式新行按行过滤", async () => {
    await startStream();
    act(() => emit(btoa("ERROR disk full\nok heartbeat\nERROR oom\n")));
    runFrame();
    expect(writtenText()).toContain("ok heartbeat");

    await userEvent.type(screen.getByPlaceholderText("asset.k8sLogsFilter"), "error");

    // 已缓冲内容按筛选重放：只留 ERROR 行
    expect(writtenText()).not.toContain("ok heartbeat");
    expect(writtenText()).toContain("ERROR disk full");
    expect(writtenText()).toContain("ERROR oom");

    // 新到日志逐行过滤
    terminalSpies.write.mockClear();
    act(() => emit(btoa("fine line\nERROR again\n")));
    runFrame();
    expect(writtenText()).not.toContain("fine line");
    expect(writtenText()).toContain("ERROR again");
  });

  it("下载把当前筛选视图保存到用户选择的文件", async () => {
    await startStream();
    act(() => emit(btoa("ERROR disk full\nok heartbeat\n")));
    runFrame();
    await userEvent.type(screen.getByPlaceholderText("asset.k8sLogsFilter"), "error");

    await userEvent.click(screen.getByRole("button", { name: "asset.k8sLogsDownload" }));

    await waitFor(() => expect(WriteTableExportFile).toHaveBeenCalled());
    expect(WriteTableExportFile).toHaveBeenCalledWith("/tmp/pod-a.log", "ERROR disk full\n", {
      encoding: "utf-8",
      append: false,
    });
  });
});
